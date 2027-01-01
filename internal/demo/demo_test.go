package demo

import (
	"context"
	"testing"
	"time"

	"github.com/clearspan-engineering/inference-slo-bench/internal/metrics"
	"github.com/clearspan-engineering/inference-slo-bench/internal/runner"
	"github.com/clearspan-engineering/inference-slo-bench/internal/workload"
)

func TestDemoServerShowsKneeAndCompletesFast(t *testing.T) {
	srv := Start()
	defer srv.Close()

	profile, err := workload.GetProfile(workload.DefaultProfileName)
	if err != nil {
		t.Fatalf("GetProfile error = %v", err)
	}
	levels, err := workload.ParseConcurrencies(DefaultDemoConcurrencies)
	if err != nil {
		t.Fatalf("ParseConcurrencies error = %v", err)
	}

	r, err := runner.New(runner.Config{
		Endpoint:      srv.URL(),
		Model:         DefaultDemoModel,
		Concurrencies: levels,
		Timeout:       15 * time.Second,
		AutoFastDemo:  true,
	})
	if err != nil {
		t.Fatalf("runner.New error = %v", err)
	}

	start := time.Now()
	raw, err := r.RunSweep(context.Background(), profile.Prompts, workload.DefaultSLO())
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("RunSweep error = %v", err)
	}

	summary := metrics.Aggregate(raw, workload.DefaultSLO())
	if summary.MaxSLOConcurrency != 8 {
		t.Errorf("MaxSLOConcurrency = %d, want 8 (levels: %+v)", summary.MaxSLOConcurrency, summary.Levels)
	}
	if summary.FirstViolationConcurrency != 16 {
		t.Errorf("FirstViolationConcurrency = %d, want 16", summary.FirstViolationConcurrency)
	}
	if elapsed > 8*time.Second {
		t.Errorf("demo sweep took too long: %v", elapsed)
	}

	projected := ProjectFullResponseGoodput(summary.MaxSLOConcurrency, summary.KneeTTFTP50Ms, summary.KneeTPOTP50Ms, profile.DefaultMaxTokens)
	if projected <= 0.4 || projected >= 4.0 {
		t.Errorf("unexpected projected goodput %.2f req/s", projected)
	}
}
