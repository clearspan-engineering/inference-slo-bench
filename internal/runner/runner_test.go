package runner

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/clearspan-engineering/inference-slo-bench/internal/workload"
)

func TestValidateEndpointSecurity(t *testing.T) {
	allowed := []string{
		"https://api.openai.com/v1/chat/completions",
		"https://vllm.internal.example.com",
		"http://localhost:8000",
		"http://127.0.0.1:8080/v1",
		"http://[::1]:11434/v1/chat/completions",
	}
	for _, raw := range allowed {
		if _, err := ValidateEndpoint(raw); err != nil {
			t.Errorf("ValidateEndpoint(%q) unexpected error: %v", raw, err)
		}
	}

	blocked := []string{
		"",
		"http://api.openai.com/v1/chat/completions",
		"http://169.254.169.254/latest/meta-data",
		"http://localhost.evil.com/v1",
		"ftp://example.com/v1",
		"https://user:pass@api.openai.com/v1",
		"https:///missing-host",
	}
	for _, raw := range blocked {
		if _, err := ValidateEndpoint(raw); err == nil {
			t.Errorf("ValidateEndpoint(%q) expected error, got nil", raw)
		}
	}
}

func TestNormalizeChatCompletionsURL(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"https://api.openai.com", "https://api.openai.com/v1/chat/completions"},
		{"https://api.openai.com/", "https://api.openai.com/v1/chat/completions"},
		{"https://api.openai.com/v1", "https://api.openai.com/v1/chat/completions"},
		{"https://api.openai.com/v1/", "https://api.openai.com/v1/chat/completions"},
		{"https://api.openai.com/v1/chat/completions", "https://api.openai.com/v1/chat/completions"},
		{"http://127.0.0.1:8000", "http://127.0.0.1:8000/v1/chat/completions"},
	}
	for _, tc := range cases {
		got, err := NormalizeChatCompletionsURL(tc.in)
		if err != nil {
			t.Fatalf("NormalizeChatCompletionsURL(%q) error = %v", tc.in, err)
		}
		if got != tc.want {
			t.Errorf("NormalizeChatCompletionsURL(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestParseSSEStreamExactTimings(t *testing.T) {
	sse := strings.Join([]string{
		": keep-alive comment",
		`data: {"choices":[{"delta":{"role":"assistant"}}]}`,
		`data: {"choices":[{"delta":{"content":"Hello"}}]}`,
		`data: {"choices":[{"delta":{"content":" world"}}]}`,
		`data: {"choices":[{"delta":{"content":"!"}}]}`,
		`data: {"choices":[],"usage":{"prompt_tokens":120,"completion_tokens":3,"total_tokens":123}}`,
		"data: [DONE]",
		"",
	}, "\n")

	base := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)
	// Timestamps called at: token 1 (+100ms), token 2 (+125ms), token 3 (+155ms), stream end (+165ms)
	ticks := []time.Duration{
		100 * time.Millisecond,
		125 * time.Millisecond,
		155 * time.Millisecond,
		165 * time.Millisecond,
	}
	idx := 0
	now := func() time.Time {
		d := ticks[len(ticks)-1]
		if idx < len(ticks) {
			d = ticks[idx]
			idx++
		}
		return base.Add(d)
	}

	sm, err := ParseSSEStream(strings.NewReader(sse), base, now)
	if err != nil {
		t.Fatalf("ParseSSEStream error = %v", err)
	}
	if math.Abs(sm.TTFTMs-100.0) > 0.001 {
		t.Errorf("TTFTMs = %.3f, want 100.0", sm.TTFTMs)
	}
	// Decode span = 55ms across 2 intervals => TPOT = 27.5ms
	if math.Abs(sm.TPOTMs-27.5) > 0.001 {
		t.Errorf("TPOTMs = %.3f, want 27.5", sm.TPOTMs)
	}
	if math.Abs(sm.E2EMs-165.0) > 0.001 {
		t.Errorf("E2EMs = %.3f, want 165.0", sm.E2EMs)
	}
	if len(sm.InterTokenLatenciesMs) != 2 || math.Abs(sm.InterTokenLatenciesMs[0]-25.0) > 0.001 || math.Abs(sm.InterTokenLatenciesMs[1]-30.0) > 0.001 {
		t.Errorf("ITL = %v, want [25, 30]", sm.InterTokenLatenciesMs)
	}
	if sm.PromptTokens != 120 || sm.CompletionTokens != 3 || sm.TokenChunks != 3 {
		t.Errorf("tokens = (%d, %d, %d), want (120, 3, 3)", sm.PromptTokens, sm.CompletionTokens, sm.TokenChunks)
	}
}

func TestSSRFRedirectBlocked(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://169.254.169.254/latest/meta-data", http.StatusFound)
	}))
	defer srv.Close()

	r, err := New(Config{
		Endpoint:         srv.URL,
		Model:            "test-model",
		Concurrencies:    []int{1},
		RequestsPerLevel: 1,
		Timeout:          5 * time.Second,
	})
	if err != nil {
		t.Fatalf("New runner error = %v", err)
	}
	prompts := []workload.PromptItem{{ID: "p1", User: "hi", EstInputTokens: 10, MaxOutputTokens: 10}}
	levels, err := r.RunSweep(context.Background(), prompts, workload.DefaultSLO())
	if err != nil {
		t.Fatalf("RunSweep error = %v", err)
	}
	reqRes := levels[0].Requests[0]
	if reqRes.Error == "" || !strings.Contains(reqRes.Error, ErrRedirectBlocked.Error()) {
		t.Errorf("expected redirect blocked error, got %q", reqRes.Error)
	}
	if reqRes.SLOPass {
		t.Error("expected SLOPass=false when redirected")
	}
}

func TestRunSweepAgainstMockSSEServer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.Error(w, "wrong path", http.StatusNotFound)
			return
		}
		if r.Header.Get("Authorization") != "Bearer test-secret-token" {
			http.Error(w, "missing auth", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "streaming unsupported", http.StatusInternalServerError)
			return
		}
		time.Sleep(15 * time.Millisecond)
		tokens := []string{"Good", " streaming", " SSE", " response", "."}
		for _, tok := range tokens {
			fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\n", tok)
			flusher.Flush()
			time.Sleep(6 * time.Millisecond)
		}
		fmt.Fprintf(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":42,\"completion_tokens\":%d}}\n\n", len(tokens))
		fmt.Fprint(w, "data: [DONE]\n\n")
		flusher.Flush()
	}))
	defer srv.Close()

	t.Setenv("TEST_BENCH_API_KEY", "test-secret-token")

	r, err := New(Config{
		Endpoint:         srv.URL,
		Model:            "llama-3.1-8b",
		APIKeyEnv:        "TEST_BENCH_API_KEY",
		Concurrencies:    []int{1, 4},
		RequestsPerLevel: 4,
		Timeout:          10 * time.Second,
	})
	if err != nil {
		t.Fatalf("New runner error = %v", err)
	}

	prompts := []workload.PromptItem{{ID: "p1", User: "hello", EstInputTokens: 20, MaxOutputTokens: 20}}
	levels, err := r.RunSweep(context.Background(), prompts, workload.DefaultSLO())
	if err != nil {
		t.Fatalf("RunSweep error = %v", err)
	}
	if len(levels) != 2 {
		t.Fatalf("got %d levels, want 2", len(levels))
	}
	for _, lvl := range levels {
		if len(lvl.Requests) != 4 {
			t.Fatalf("concurrency %d: got %d requests, want 4", lvl.Concurrency, len(lvl.Requests))
		}
		for _, req := range lvl.Requests {
			if req.Error != "" {
				t.Fatalf("unexpected request error: %s", req.Error)
			}
			if !req.SLOPass {
				t.Errorf("expected SLOPass=true, got false (reasons=%v, ttft=%.1f, tpot=%.1f)", req.ViolationReasons, req.TTFTMs, req.TPOTMs)
			}
			if req.InputTokens != 42 || req.OutputTokens != 5 {
				t.Errorf("tokens = (%d, %d), want (42, 5)", req.InputTokens, req.OutputTokens)
			}
		}
	}
}

func TestSanitizeErrorRedactsSecret(t *testing.T) {
	got := sanitizeError(errors.New("auth failed with sk-super-secret-123"), "sk-super-secret-123")
	if strings.Contains(got, "sk-super-secret-123") {
		t.Fatalf("secret leaked in error: %s", got)
	}
}
