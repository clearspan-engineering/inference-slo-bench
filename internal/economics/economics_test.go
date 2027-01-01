package economics

import (
	"math"
	"os"
	"path/filepath"
	"testing"
)

func TestAnalyzeBreakEvenCurves(t *testing.T) {
	cat := DefaultCatalog()
	// Verify all required GPU and API presets exist.
	for _, id := range []string{"gke-l4-1x", "gke-l4-4x", "gke-a100-80gb-1x", "gke-h100-80gb-1x", "eks-g6e-xl-l40s", "eks-p5-h100"} {
		if _, ok := cat.GPUs[id]; !ok {
			t.Errorf("missing GPU preset %q", id)
		}
	}
	for _, id := range []string{"gemini-2.5-flash", "gemini-2.5-pro", "claude-sonnet", "gpt-4o", "gpt-4o-mini"} {
		if _, ok := cat.APIs[id]; !ok {
			t.Errorf("missing API preset %q", id)
		}
	}

	report, err := Analyze(cat, AnalysisInput{
		GPUProfileID:          "gke-l4-4x",
		TargetAPIID:           "claude-sonnet",
		SustainableGoodputRPS: 1.2,
		AvgInputTokens:        2400,
		AvgOutputTokens:       350,
		DailyRequests:         50_000,
		HeadroomFactor:        1.4,
		PeakToAvgRatio:        2.0,
		MinReplicas:           2,
	})
	if err != nil {
		t.Fatalf("Analyze failed: %v", err)
	}

	if len(report.VolumeCurve) != len(StandardDailyVolumes) {
		t.Fatalf("VolumeCurve length = %d, want %d", len(report.VolumeCurve), len(StandardDailyVolumes))
	}
	if report.Recommendation != RecommendSelfHostGPU {
		t.Errorf("Recommendation = %s, want %s (gpu=$%.0f, api=$%.0f)",
			report.Recommendation, RecommendSelfHostGPU, report.ActiveGPUMonthlyAtTarget, report.TargetAPIMonthlyAtTarget)
	}
	if report.MonthlySavingsUSD <= 0 {
		t.Errorf("expected positive monthly savings, got %.2f", report.MonthlySavingsUSD)
	}

	// Confirm target API is sorted first in APIComparisons and break-even math is exact.
	if report.APIComparisons[0].API.ID != "claude-sonnet" {
		t.Errorf("first comparison = %s, want claude-sonnet", report.APIComparisons[0].API.ID)
	}
	beDaily := report.APIComparisons[0].ActiveBreakEvenDailyReqs
	if !report.APIComparisons[0].ActiveBreakEvenReachable || beDaily <= 0 {
		t.Fatalf("expected reachable break-even, got reachable=%v daily=%d",
			report.APIComparisons[0].ActiveBreakEvenReachable, beDaily)
	}
	// Verify at beDaily, API monthly cost >= minReplicas * replicaMonthlyCost.
	apiAtBE := float64(beDaily) * DaysPerMonth * report.APIComparisons[0].CostPerRequestUSD
	minGPU := float64(report.MinReplicas) * report.ActiveReplicaMonthlyUSD
	if apiAtBE+0.01 < minGPU {
		t.Errorf("at break-even %d req/day: api=$%.2f < minGPU=$%.2f", beDaily, apiAtBE, minGPU)
	}
}

func TestAnalyzeStayOnAPIForCheapFlashAndExpensiveGPU(t *testing.T) {
	cat := DefaultCatalog()
	report, err := Analyze(cat, AnalysisInput{
		GPUProfileID:          "gke-h100-80gb-1x",
		TargetAPIID:           "gemini-2.5-flash",
		SustainableGoodputRPS: 1.5,
		AvgInputTokens:        2400,
		AvgOutputTokens:       350,
		DailyRequests:         100_000,
		HeadroomFactor:        1.4,
		PeakToAvgRatio:        2.0,
		MinReplicas:           2,
	})
	if err != nil {
		t.Fatalf("Analyze failed: %v", err)
	}
	if report.Recommendation != RecommendStayOnAPI {
		t.Errorf("Recommendation = %s, want STAY_ON_API", report.Recommendation)
	}
	if report.APIComparisons[0].ActiveBreakEvenReachable {
		t.Errorf("expected unreachable break-even for H100 vs Gemini Flash at 1.5 RPS, got %d req/day",
			report.APIComparisons[0].ActiveBreakEvenDailyReqs)
	}
}

func TestAnalyzeHybridSpilloverZone(t *testing.T) {
	cat := DefaultCatalog()
	// 2 replicas of gke-l4-4x on-demand = $5,037/mo.
	// claude-sonnet @ 2400 in / 350 out = $0.01245/req => 13,500 req/day = $5,042.25/mo (ratio ~ 1.00 -> HYBRID_SPILLOVER).
	report, err := Analyze(cat, AnalysisInput{
		GPUProfileID:          "gke-l4-4x",
		TargetAPIID:           "claude-sonnet",
		SustainableGoodputRPS: 1.5,
		AvgInputTokens:        2400,
		AvgOutputTokens:       350,
		DailyRequests:         13_500,
		HeadroomFactor:        1.4,
		PeakToAvgRatio:        2.0,
		MinReplicas:           2,
	})
	if err != nil {
		t.Fatalf("Analyze failed: %v", err)
	}
	if report.Recommendation != RecommendHybridSpillover {
		t.Errorf("Recommendation = %s, want HYBRID_SPILLOVER (gpu=$%.2f api=$%.2f)",
			report.Recommendation, report.ActiveGPUMonthlyAtTarget, report.TargetAPIMonthlyAtTarget)
	}
}

func TestPricingCatalogLoadOverrides(t *testing.T) {
	cat := DefaultCatalog()
	dir := t.TempDir()
	path := filepath.Join(dir, "pricing.json")
	payload := `{
		"gpus": {
			"custom-b200": {
				"name": "Custom 1x B200",
				"cloud": "OnPrem",
				"accelerator": "NVIDIA B200",
				"gpuCount": 1,
				"vramGb": 192,
				"onDemandHourlyUsd": 14.0,
				"spotOrCudHourlyUsd": 9.5
			}
		},
		"apis": {
			"claude-sonnet": {
				"name": "Claude Sonnet Enterprise",
				"provider": "Anthropic",
				"inputPer1MUsd": 2.40,
				"outputPer1MUsd": 12.00
			}
		}
	}`
	if err := os.WriteFile(path, []byte(payload), 0o600); err != nil {
		t.Fatalf("write override file: %v", err)
	}
	if err := cat.LoadOverrides(path); err != nil {
		t.Fatalf("LoadOverrides failed: %v", err)
	}
	if g, ok := cat.GPUs["custom-b200"]; !ok || math.Abs(g.OnDemandHourlyUSD-14.0) > 0.001 {
		t.Errorf("custom GPU override not applied: %+v", g)
	}
	if a := cat.APIs["claude-sonnet"]; math.Abs(a.InputPer1MUSD-2.40) > 0.001 {
		t.Errorf("API override not applied: %+v", a)
	}
}
