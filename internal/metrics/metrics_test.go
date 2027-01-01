package metrics

import (
	"math"
	"testing"
	"time"

	"github.com/clearspan-engineering/inference-slo-bench/internal/runner"
	"github.com/clearspan-engineering/inference-slo-bench/internal/workload"
)

func TestPercentileMath(t *testing.T) {
	in := []float64{50, 10, 40, 20, 30}
	if got := Percentile(in, 50); math.Abs(got-30) > 0.001 {
		t.Errorf("P50 = %.3f, want 30", got)
	}
	// Ensure caller slice was not mutated.
	if in[0] != 50 {
		t.Errorf("Percentile mutated input slice: %v", in)
	}
	if got := Percentile(in, 95); math.Abs(got-48) > 0.001 {
		t.Errorf("P95 = %.3f, want 48", got)
	}
	if got := Percentile(in, 99); math.Abs(got-49.6) > 0.001 {
		t.Errorf("P99 = %.3f, want 49.6", got)
	}
	if got := Percentile(nil, 95); got != 0 {
		t.Errorf("empty slice percentile = %.3f, want 0", got)
	}
}

func TestAggregateIdentifiesKneeOfCurve(t *testing.T) {
	slo := workload.SLOTargets{TTFTMs: 500, TPOTMs: 40, E2EMs: 8000}
	raw := []runner.LevelRawResult{
		{
			Concurrency: 4,
			Duration:    1 * time.Second,
			Requests: []runner.RequestResult{
				{StatusCode: 200, TTFTMs: 120, TPOTMs: 18, E2EMs: 500, InterTokenLatenciesMs: []float64{17, 19}, InputTokens: 2400, OutputTokens: 100, SLOPass: true},
				{StatusCode: 200, TTFTMs: 140, TPOTMs: 20, E2EMs: 540, InterTokenLatenciesMs: []float64{19, 21}, InputTokens: 2400, OutputTokens: 100, SLOPass: true},
				{StatusCode: 200, TTFTMs: 160, TPOTMs: 22, E2EMs: 600, InterTokenLatenciesMs: []float64{21, 23}, InputTokens: 2400, OutputTokens: 100, SLOPass: true},
				{StatusCode: 200, TTFTMs: 180, TPOTMs: 24, E2EMs: 660, InterTokenLatenciesMs: []float64{23, 25}, InputTokens: 2400, OutputTokens: 100, SLOPass: true},
			},
		},
		{
			Concurrency: 8,
			Duration:    1 * time.Second,
			Requests: []runner.RequestResult{
				{StatusCode: 200, TTFTMs: 250, TPOTMs: 28, E2EMs: 900, InterTokenLatenciesMs: []float64{26, 30}, InputTokens: 2400, OutputTokens: 100, SLOPass: true},
				{StatusCode: 200, TTFTMs: 290, TPOTMs: 31, E2EMs: 980, InterTokenLatenciesMs: []float64{29, 33}, InputTokens: 2400, OutputTokens: 100, SLOPass: true},
				{StatusCode: 200, TTFTMs: 320, TPOTMs: 33, E2EMs: 1050, InterTokenLatenciesMs: []float64{31, 35}, InputTokens: 2400, OutputTokens: 100, SLOPass: true},
				{StatusCode: 200, TTFTMs: 360, TPOTMs: 35, E2EMs: 1120, InterTokenLatenciesMs: []float64{33, 37}, InputTokens: 2400, OutputTokens: 100, SLOPass: true},
				{StatusCode: 200, TTFTMs: 390, TPOTMs: 37, E2EMs: 1180, InterTokenLatenciesMs: []float64{35, 39}, InputTokens: 2400, OutputTokens: 100, SLOPass: true},
				{StatusCode: 200, TTFTMs: 410, TPOTMs: 38, E2EMs: 1200, InterTokenLatenciesMs: []float64{36, 40}, InputTokens: 2400, OutputTokens: 100, SLOPass: true},
			},
		},
		{
			Concurrency: 16,
			Duration:    1 * time.Second,
			Requests: []runner.RequestResult{
				{StatusCode: 200, TTFTMs: 550, TPOTMs: 45, E2EMs: 1500, InterTokenLatenciesMs: []float64{43, 47}, InputTokens: 2400, OutputTokens: 100, SLOPass: false},
				{StatusCode: 200, TTFTMs: 620, TPOTMs: 48, E2EMs: 1650, InterTokenLatenciesMs: []float64{46, 50}, InputTokens: 2400, OutputTokens: 100, SLOPass: false},
				{StatusCode: 503, Error: "HTTP 503: overloaded", SLOPass: false},
			},
		},
	}

	summary := Aggregate(raw, slo)
	if summary.MaxSLOConcurrency != 8 {
		t.Errorf("MaxSLOConcurrency = %d, want 8", summary.MaxSLOConcurrency)
	}
	if summary.FirstViolationConcurrency != 16 {
		t.Errorf("FirstViolationConcurrency = %d, want 16", summary.FirstViolationConcurrency)
	}
	if math.Abs(summary.SustainableGoodputReqPerSec-6.0) > 0.01 {
		t.Errorf("SustainableGoodputReqPerSec = %.2f, want 6.00", summary.SustainableGoodputReqPerSec)
	}
	lvl16, ok := summary.LevelByConcurrency(16)
	if !ok {
		t.Fatal("expected level 16 in summary")
	}
	if lvl16.LevelSLOPass {
		t.Error("expected level 16 LevelSLOPass=false")
	}
	if lvl16.GoodputReqPerSec != 0 {
		t.Errorf("expected level 16 goodput=0, got %.2f", lvl16.GoodputReqPerSec)
	}
	if len(lvl16.BreachReasons) < 2 {
		t.Errorf("expected multiple breach reasons at C=16, got %v", lvl16.BreachReasons)
	}
}
