package demo

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"time"

	"github.com/clearspan-engineering/inference-slo-bench/internal/workload"
)

const (
	// DefaultDemoModel is the representative open-weights model shown in offline --demo runs.
	DefaultDemoModel = "meta-llama/Llama-3.1-70B-Instruct-FP8"
	// DefaultDemoConcurrencies sweeps cleanly across the KV-cache knee (C=8 -> C=16 -> C=24).
	DefaultDemoConcurrencies = "1,4,8,16,24"
	// DemoStreamTokens is the number of real SSE token chunks emitted per demo request
	// so the full 5-level sweep completes in ~2 seconds while preserving authentic TTFT/TPOT physics.
	DemoStreamTokens = 6
)

// Server wraps an in-process realistic streaming SSE mock vLLM server.
type Server struct {
	httpServer *httptest.Server
	active     atomic.Int64
	seq        atomic.Uint64
}

type mockChatRequest struct {
	Model     string `json:"model"`
	MaxTokens int    `json:"max_tokens"`
	Messages  []struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	} `json:"messages"`
}

// Start launches an in-process localhost OpenAI-compatible SSE server modeling continuous batching
// and KV-cache queuing saturation as concurrency rises.
func Start() *Server {
	s := &Server{}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/chat/completions", s.handleChatCompletions)
	s.httpServer = httptest.NewServer(mux)
	return s
}

// URL returns the loopback base URL (http://127.0.0.1:<port>).
func (s *Server) URL() string {
	return s.httpServer.URL
}

// Close shuts down the in-process mock server.
func (s *Server) Close() {
	if s.httpServer != nil {
		s.httpServer.Close()
	}
}

// ProjectFullResponseGoodput translates measured knee concurrency + TTFT/TPOT into the
// sustainable full-length request goodput (req/s) for a target completion token count.
func ProjectFullResponseGoodput(kneeConcurrency int, ttftP50Ms, tpotP50Ms float64, targetOutputTokens int) float64 {
	if kneeConcurrency <= 0 || targetOutputTokens <= 0 {
		return 0
	}
	fullE2ESec := (ttftP50Ms + float64(targetOutputTokens)*tpotP50Ms) / 1000.0
	if fullE2ESec <= 0 {
		return 0
	}
	return float64(kneeConcurrency) / fullE2ESec
}

func (s *Server) handleChatCompletions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, 2*1024*1024))
	if err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	var req mockChatRequest
	if err := json.Unmarshal(body, &req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}

	// Estimate prompt tokens from actual received messages so RAG token volume is authentic.
	var totalPromptChars strings.Builder
	for _, m := range req.Messages {
		totalPromptChars.WriteString(m.Content)
		totalPromptChars.WriteByte(' ')
	}
	promptTokens := workload.EstimateTokens(totalPromptChars.String())
	if promptTokens == 0 {
		promptTokens = 2400
	}

	reqSeq := s.seq.Add(1)
	s.active.Add(1)
	defer s.active.Add(-1)

	// Brief micro-batching tick so simultaneous requests in a concurrency wave observe the true active batch size.
	select {
	case <-time.After(4 * time.Millisecond):
	case <-r.Context().Done():
		return
	}

	batchSize := int(s.active.Load())
	if batchSize < 1 {
		batchSize = 1
	}

	ttftMs := computeTTFTMs(batchSize, reqSeq)
	select {
	case <-time.After(time.Duration(ttftMs * float64(time.Millisecond))):
	case <-r.Context().Done():
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	sampleTokens := []string{
		"Based", " on", " retrieved", " telemetry,", " KV-cache", " headroom.",
	}
	tokenCount := DemoStreamTokens
	if req.MaxTokens > 0 && req.MaxTokens < tokenCount {
		tokenCount = req.MaxTokens
	}

	for i := 0; i < tokenCount; i++ {
		if i > 0 {
			curActive := int(s.active.Load())
			if curActive < batchSize {
				// Blend current and initial batch to avoid artificial tail speedup as wave drains.
				curActive = (curActive + batchSize) / 2
			}
			tpotMs := computeTPOTMs(curActive, reqSeq+uint64(i))
			select {
			case <-time.After(time.Duration(tpotMs * float64(time.Millisecond))):
			case <-r.Context().Done():
				return
			}
		}

		tok := sampleTokens[i%len(sampleTokens)]
		fmt.Fprintf(w, "data: {\"id\":\"chatcmpl-demo-%d\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"content\":%q},\"finish_reason\":null}]}\n\n", reqSeq, tok)
		flusher.Flush()
	}

	fmt.Fprintf(w, "data: {\"id\":\"chatcmpl-demo-%d\",\"object\":\"chat.completion.chunk\",\"choices\":[],\"usage\":{\"prompt_tokens\":%d,\"completion_tokens\":%d,\"total_tokens\":%d}}\n\n",
		reqSeq, promptTokens, tokenCount, promptTokens+tokenCount)
	fmt.Fprint(w, "data: [DONE]\n\n")
	flusher.Flush()
}

// computeTTFTMs models continuous batching prefill latency + KV-cache queuing knee above C=10.
func computeTTFTMs(batchSize int, seq uint64) float64 {
	// Deterministic small jitter in [-6%, +8%] for realistic P50 vs P95 spread without flakiness.
	jitter := 0.94 + float64(seq%15)*0.01

	var base float64
	if batchSize <= 10 {
		// Smooth linear prefill contention below KV-cache saturation:
		// C=1 -> ~54ms, C=4 -> ~117ms, C=8 -> ~201ms.
		base = 54.0 + 21.0*float64(batchSize-1)
	} else {
		// Sharp KV-cache / scheduler queuing cliff above C=10:
		// C=16 -> ~565ms (breaches 500ms SLO), C=24 -> ~845ms.
		base = 243.0 + 53.5*float64(batchSize-10)
		if base > 900.0 {
			base = 900.0
		}
	}
	return base * jitter
}

// computeTPOTMs models HBM memory-bandwidth decode latency across active concurrent sequences.
func computeTPOTMs(batchSize int, seq uint64) float64 {
	jitter := 0.95 + float64(seq%11)*0.01

	var base float64
	if batchSize <= 10 {
		// C=1 -> ~12ms, C=4 -> ~15.8ms, C=8 -> ~20.8ms (comfortably < 40ms SLO).
		base = 12.0 + 1.25*float64(batchSize-1)
	} else {
		// Bandwidth saturation + KV block pressure:
		// C=16 -> ~44.5ms (breaches 40ms SLO), C=24 -> ~62ms.
		base = 24.5 + 3.35*float64(batchSize-10)
		if base > 66.0 {
			base = 66.0
		}
	}
	return base * jitter
}
