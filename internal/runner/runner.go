package runner

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/clearspan-engineering/inference-slo-bench/internal/workload"
)

const (
	// MaxResponseBytes caps each SSE response body at 10 MiB.
	MaxResponseBytes = 10 * 1024 * 1024
	// DefaultTimeout is the per-request HTTP timeout.
	DefaultTimeout = 120 * time.Second
	// DefaultAPIKeyEnv is the default environment variable for Bearer tokens.
	DefaultAPIKeyEnv = "OPENAI_API_KEY"
)

// ErrRedirectBlocked is returned when a target responds with an HTTP 3xx redirect.
var ErrRedirectBlocked = errors.New("HTTP redirects are disabled (SSRF defense)")

// Config controls the streaming benchmark runner.
type Config struct {
	Endpoint         string
	Model            string
	APIKeyEnv        string
	Concurrencies    []int
	RequestsPerLevel int // 0 = auto-size based on concurrency
	Timeout          time.Duration
	Temperature      float64
	ExtraHeaders     map[string]string
	// AllowAutoSmallC1 trims C=1 auto request count (used by --demo for fast execution).
	AutoFastDemo bool
}

// RequestResult captures full streaming telemetry for a single LLM request.
type RequestResult struct {
	PromptID              string    `json:"promptId"`
	StatusCode            int       `json:"statusCode"`
	Error                 string    `json:"error,omitempty"`
	TTFTMs                float64   `json:"ttftMs"`
	TPOTMs                float64   `json:"tpotMs"`
	E2EMs                 float64   `json:"e2eMs"`
	InterTokenLatenciesMs []float64 `json:"-"`
	InputTokens           int       `json:"inputTokens"`
	OutputTokens          int       `json:"outputTokens"`
	TokenChunks           int       `json:"tokenChunks"`
	OutputTokPerSec       float64   `json:"outputTokPerSec"`
	SLOPass               bool      `json:"sloPass"`
	ViolationReasons      []string  `json:"violationReasons,omitempty"`
}

// LevelRawResult stores raw per-request outcomes and wall-clock timing for one concurrency level.
type LevelRawResult struct {
	Concurrency int
	Duration    time.Duration
	Requests    []RequestResult
}

// ValidateEndpoint enforces HTTPS for remote hosts and restricts plaintext HTTP to loopback hosts.
func ValidateEndpoint(rawURL string) (*url.URL, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return nil, errors.New("endpoint URL is required")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return nil, fmt.Errorf("invalid endpoint URL: %w", err)
	}
	if u.User != nil {
		return nil, errors.New("endpoint URL must not contain embedded credentials")
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return nil, errors.New("endpoint URL must include a host")
	}
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "https":
		return u, nil
	case "http":
		if isLoopbackHost(host) {
			return u, nil
		}
		return nil, fmt.Errorf("remote endpoint %q must use https:// (plaintext http:// is restricted to localhost/127.0.0.1)", host)
	default:
		return nil, fmt.Errorf("unsupported endpoint scheme %q: must be https (or http for localhost)", u.Scheme)
	}
}

func isLoopbackHost(host string) bool {
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

// NormalizeChatCompletionsURL validates the endpoint and appends /v1/chat/completions when a base URL is supplied.
func NormalizeChatCompletionsURL(rawURL string) (string, error) {
	u, err := ValidateEndpoint(rawURL)
	if err != nil {
		return "", err
	}
	path := strings.TrimRight(u.Path, "/")
	switch {
	case path == "":
		u.Path = "/v1/chat/completions"
	case strings.HasSuffix(path, "/chat/completions"):
		u.Path = path
	case strings.HasSuffix(path, "/v1"):
		u.Path = path + "/chat/completions"
	default:
		// Preserve explicit custom paths if caller provided a full completions route.
		u.Path = path
	}
	return u.String(), nil
}

// NewSecureHTTPClient builds a hardened HTTP client with redirects disabled and explicit timeouts.
func NewSecureHTTPClient(timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	transport := &http.Transport{
		MaxIdleConns:          256,
		MaxIdleConnsPerHost:   256,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		ResponseHeaderTimeout: timeout,
	}
	return &http.Client{
		Transport: transport,
		Timeout:   timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return fmt.Errorf("%w: refused redirect to %s", ErrRedirectBlocked, req.URL.Host)
		},
	}
}

// Runner executes concurrent SSE streaming benchmarks against an OpenAI-compatible endpoint.
type Runner struct {
	cfg      Config
	endpoint string
	apiKey   string
	client   *http.Client
}

// New creates a validated Runner instance.
func New(cfg Config) (*Runner, error) {
	endpoint, err := NormalizeChatCompletionsURL(cfg.Endpoint)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(cfg.Model) == "" {
		return nil, errors.New("model name is required")
	}
	if len(cfg.Concurrencies) == 0 {
		return nil, errors.New("at least one concurrency level is required")
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = DefaultTimeout
	}
	keyEnv := strings.TrimSpace(cfg.APIKeyEnv)
	if keyEnv == "" {
		keyEnv = DefaultAPIKeyEnv
	}
	apiKey := strings.TrimSpace(os.Getenv(keyEnv))

	return &Runner{
		cfg:      cfg,
		endpoint: endpoint,
		apiKey:   apiKey,
		client:   NewSecureHTTPClient(cfg.Timeout),
	}, nil
}

// Endpoint returns the normalized target URL.
func (r *Runner) Endpoint() string {
	return r.endpoint
}

// RunSweep executes all configured concurrency levels sequentially.
func (r *Runner) RunSweep(ctx context.Context, prompts []workload.PromptItem, slo workload.SLOTargets) ([]LevelRawResult, error) {
	if len(prompts) == 0 {
		return nil, errors.New("prompt list cannot be empty")
	}
	if err := slo.Validate(); err != nil {
		return nil, err
	}

	results := make([]LevelRawResult, 0, len(r.cfg.Concurrencies))
	for _, concurrency := range r.cfg.Concurrencies {
		if err := ctx.Err(); err != nil {
			return results, err
		}
		reqCount := r.requestsForLevel(concurrency)
		lvl := r.runLevel(ctx, concurrency, reqCount, prompts, slo)
		results = append(results, lvl)
	}
	return results, nil
}

func (r *Runner) requestsForLevel(concurrency int) int {
	if r.cfg.RequestsPerLevel > 0 {
		return r.cfg.RequestsPerLevel
	}
	if r.cfg.AutoFastDemo {
		switch {
		case concurrency <= 1:
			return 3
		case concurrency <= 4:
			return 4
		default:
			return concurrency
		}
	}
	if concurrency < 8 {
		return 8
	}
	return concurrency * 2
}

func (r *Runner) runLevel(ctx context.Context, concurrency, reqCount int, prompts []workload.PromptItem, slo workload.SLOTargets) LevelRawResult {
	jobs := make(chan int, reqCount)
	for i := 0; i < reqCount; i++ {
		jobs <- i
	}
	close(jobs)

	out := make([]RequestResult, reqCount)
	var wg sync.WaitGroup
	workers := concurrency
	if workers > reqCount {
		workers = reqCount
	}

	levelStart := time.Now()
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				prompt := prompts[idx%len(prompts)]
				out[idx] = r.executeOne(ctx, prompt, slo)
			}
		}()
	}
	wg.Wait()
	levelDuration := time.Since(levelStart)

	return LevelRawResult{
		Concurrency: concurrency,
		Duration:    levelDuration,
		Requests:    out,
	}
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type streamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

type chatCompletionRequest struct {
	Model         string        `json:"model"`
	Messages      []chatMessage `json:"messages"`
	MaxTokens     int           `json:"max_tokens,omitempty"`
	Stream        bool          `json:"stream"`
	StreamOptions streamOptions `json:"stream_options"`
	Temperature   float64       `json:"temperature"`
}

type sseChunk struct {
	Choices []struct {
		Delta struct {
			Content          string            `json:"content"`
			ReasoningContent string            `json:"reasoning_content"`
			ToolCalls        []json.RawMessage `json:"tool_calls"`
		} `json:"delta"`
		FinishReason *string `json:"finish_reason"`
	} `json:"choices"`
	Usage *struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
		TotalTokens      int `json:"total_tokens"`
	} `json:"usage"`
	Error *struct {
		Message string `json:"message"`
		Type    string `json:"type"`
	} `json:"error"`
}

// StreamMetrics contains parsed SSE streaming metrics for one request.
type StreamMetrics struct {
	TTFTMs                float64
	TPOTMs                float64
	E2EMs                 float64
	InterTokenLatenciesMs []float64
	PromptTokens          int
	CompletionTokens      int
	TokenChunks           int
}

func (r *Runner) executeOne(ctx context.Context, prompt workload.PromptItem, slo workload.SLOTargets) RequestResult {
	res := RequestResult{
		PromptID:    prompt.ID,
		InputTokens: prompt.EstInputTokens,
	}

	messages := make([]chatMessage, 0, 2)
	if prompt.System != "" {
		messages = append(messages, chatMessage{Role: "system", Content: prompt.System})
	}
	messages = append(messages, chatMessage{Role: "user", Content: prompt.User})

	payload := chatCompletionRequest{
		Model:         r.cfg.Model,
		Messages:      messages,
		MaxTokens:     prompt.MaxOutputTokens,
		Stream:        true,
		StreamOptions: streamOptions{IncludeUsage: true},
		Temperature:   r.cfg.Temperature,
	}
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		res.Error = fmt.Sprintf("marshal request: %v", err)
		res.ViolationReasons = []string{"ERROR"}
		return res
	}

	reqCtx, cancel := context.WithTimeout(ctx, r.cfg.Timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, r.endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		res.Error = fmt.Sprintf("build request: %v", err)
		res.ViolationReasons = []string{"ERROR"}
		return res
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	if r.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+r.apiKey)
	}
	for k, v := range r.cfg.ExtraHeaders {
		req.Header.Set(k, v)
	}

	start := time.Now()
	resp, err := r.client.Do(req)
	if err != nil {
		res.E2EMs = durationMs(time.Since(start))
		res.Error = sanitizeError(err, r.apiKey)
		res.ViolationReasons = []string{"ERROR"}
		return res
	}
	defer resp.Body.Close()
	res.StatusCode = resp.StatusCode

	limitedBody := io.LimitReader(resp.Body, MaxResponseBytes)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippet, _ := io.ReadAll(io.LimitReader(limitedBody, 512))
		res.E2EMs = durationMs(time.Since(start))
		res.Error = fmt.Sprintf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(snippet)))
		res.ViolationReasons = []string{"ERROR"}
		return res
	}

	sm, err := ParseSSEStream(limitedBody, start, time.Now)
	if err != nil {
		res.E2EMs = durationMs(time.Since(start))
		res.Error = sanitizeError(err, r.apiKey)
		res.ViolationReasons = []string{"ERROR"}
		return res
	}

	res.TTFTMs = sm.TTFTMs
	res.TPOTMs = sm.TPOTMs
	res.E2EMs = sm.E2EMs
	res.InterTokenLatenciesMs = sm.InterTokenLatenciesMs
	res.TokenChunks = sm.TokenChunks
	if sm.PromptTokens > 0 {
		res.InputTokens = sm.PromptTokens
	}
	if sm.CompletionTokens > 0 {
		res.OutputTokens = sm.CompletionTokens
	} else {
		res.OutputTokens = sm.TokenChunks
	}
	if res.E2EMs > 0 && res.OutputTokens > 0 {
		res.OutputTokPerSec = float64(res.OutputTokens) / (res.E2EMs / 1000.0)
	}

	evaluateSLO(&res, slo)
	return res
}

// ParseSSEStream reads an OpenAI-compatible text/event-stream response and computes TTFT, TPOT, ITL, and E2E timings.
func ParseSSEStream(r io.Reader, start time.Time, now func() time.Time) (StreamMetrics, error) {
	if now == nil {
		now = time.Now
	}
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)

	var (
		sm              StreamMetrics
		firstTokenTime  time.Time
		lastTokenTime   time.Time
		hasFirstToken   bool
		sawAnyEvent     bool
		accumulatedText strings.Builder
	)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, ":") || strings.HasPrefix(line, "event:") {
			continue
		}
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" {
			continue
		}
		sawAnyEvent = true
		if data == "[DONE]" {
			break
		}

		var chunk sseChunk
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			return sm, fmt.Errorf("parse SSE JSON chunk: %w", err)
		}
		if chunk.Error != nil && chunk.Error.Message != "" {
			return sm, fmt.Errorf("stream error (%s): %s", chunk.Error.Type, chunk.Error.Message)
		}

		if chunk.Usage != nil {
			if chunk.Usage.PromptTokens > 0 {
				sm.PromptTokens = chunk.Usage.PromptTokens
			}
			if chunk.Usage.CompletionTokens > 0 {
				sm.CompletionTokens = chunk.Usage.CompletionTokens
			}
		}

		hasTokenDelta := false
		for _, choice := range chunk.Choices {
			if choice.Delta.Content != "" {
				hasTokenDelta = true
				accumulatedText.WriteString(choice.Delta.Content)
			} else if choice.Delta.ReasoningContent != "" {
				hasTokenDelta = true
				accumulatedText.WriteString(choice.Delta.ReasoningContent)
			} else if len(choice.Delta.ToolCalls) > 0 {
				hasTokenDelta = true
			}
		}

		if hasTokenDelta {
			ts := now()
			sm.TokenChunks++
			if !hasFirstToken {
				hasFirstToken = true
				firstTokenTime = ts
				lastTokenTime = ts
				sm.TTFTMs = durationMs(ts.Sub(start))
			} else {
				itl := durationMs(ts.Sub(lastTokenTime))
				if itl < 0 {
					itl = 0
				}
				sm.InterTokenLatenciesMs = append(sm.InterTokenLatenciesMs, itl)
				lastTokenTime = ts
			}
		}
	}

	if err := scanner.Err(); err != nil {
		return sm, fmt.Errorf("read SSE stream: %w", err)
	}
	if !sawAnyEvent {
		return sm, errors.New("empty SSE response stream")
	}
	if !hasFirstToken {
		return sm, errors.New("SSE stream completed with zero generated token chunks")
	}

	end := now()
	sm.E2EMs = durationMs(end.Sub(start))
	if sm.E2EMs < sm.TTFTMs {
		sm.E2EMs = sm.TTFTMs
	}

	if sm.CompletionTokens == 0 {
		if sm.TokenChunks > 0 {
			sm.CompletionTokens = sm.TokenChunks
		} else {
			sm.CompletionTokens = workload.EstimateTokens(accumulatedText.String())
		}
	}

	// Compute TPOT over decode window: (lastTokenTime - firstTokenTime) / (tokens - 1).
	// When the server emits 1 token per SSE chunk (standard vLLM/SGLang/OpenAI), CompletionTokens == TokenChunks.
	decodeSpanMs := durationMs(lastTokenTime.Sub(firstTokenTime))
	if decodeSpanMs < 0 {
		decodeSpanMs = 0
	}
	denom := sm.CompletionTokens - 1
	if denom <= 0 && sm.TokenChunks > 1 {
		denom = sm.TokenChunks - 1
	}
	if denom > 0 {
		sm.TPOTMs = decodeSpanMs / float64(denom)
	}

	return sm, nil
}

func evaluateSLO(res *RequestResult, slo workload.SLOTargets) {
	if res.Error != "" || res.StatusCode < 200 || res.StatusCode >= 300 {
		res.SLOPass = false
		res.ViolationReasons = append(res.ViolationReasons, "ERROR")
		return
	}
	var reasons []string
	if res.TTFTMs > slo.TTFTMs {
		reasons = append(reasons, "TTFT")
	}
	if res.TPOTMs > slo.TPOTMs {
		reasons = append(reasons, "TPOT")
	}
	if slo.E2EMs > 0 && res.E2EMs > slo.E2EMs {
		reasons = append(reasons, "E2E")
	}
	res.ViolationReasons = reasons
	res.SLOPass = len(reasons) == 0
}

func durationMs(d time.Duration) float64 {
	return float64(d) / float64(time.Millisecond)
}

func sanitizeError(err error, secret string) string {
	msg := err.Error()
	if secret != "" {
		msg = strings.ReplaceAll(msg, secret, "[REDACTED]")
	}
	return msg
}
