package metrics

import (
	"fmt"
	"math"
	"sort"

	"github.com/clearspan-engineering/inference-slo-bench/internal/runner"
	"github.com/clearspan-engineering/inference-slo-bench/internal/workload"
)

// Percentiles holds summary distribution statistics for a latency metric (in ms).
type Percentiles struct {
	Min  float64 `json:"min"`
	Mean float64 `json:"mean"`
	P50  float64 `json:"p50"`
	P90  float64 `json:"p90"`
	P95  float64 `json:"p95"`
	P99  float64 `json:"p99"`
	Max  float64 `json:"max"`
}

// LevelSummary aggregates all metrics for a single concurrency level.
type LevelSummary struct {
	Concurrency            int         `json:"concurrency"`
	TotalRequests          int         `json:"totalRequests"`
	SuccessRequests        int         `json:"successRequests"`
	ErrorRequests          int         `json:"errorRequests"`
	ErrorRatePct           float64     `json:"errorRatePct"`
	SLOPassRequests        int         `json:"sloPassRequests"`
	SLOAttainmentPct       float64     `json:"sloAttainmentPct"`
	DurationSec            float64     `json:"durationSec"`
	TotalReqPerSec         float64     `json:"totalReqPerSec"`
	GoodputReqPerSec       float64     `json:"goodputReqPerSec"`
	TotalOutputTokPerSec   float64     `json:"totalOutputTokPerSec"`
	GoodputOutputTokPerSec float64     `json:"goodputOutputTokPerSec"`
	AvgInputTokens         float64     `json:"avgInputTokens"`
	AvgOutputTokens        float64     `json:"avgOutputTokens"`
	TTFT                   Percentiles `json:"ttftMs"`
	TPOT                   Percentiles `json:"tpotMs"`
	ITL                    Percentiles `json:"itlMs"`
	E2E                    Percentiles `json:"e2eMs"`
	LevelSLOPass           bool        `json:"levelSloPass"`
	BreachReasons          []string    `json:"breachReasons,omitempty"`
}

// SweepSummary summarizes the entire concurrency sweep and identifies the knee of the curve.
type SweepSummary struct {
	SLOTargets                  workload.SLOTargets `json:"sloTargets"`
	Levels                      []LevelSummary      `json:"levels"`
	MaxSLOConcurrency           int                 `json:"maxSloConcurrency"`
	FirstViolationConcurrency   int                 `json:"firstViolationConcurrency"`
	SustainableGoodputReqPerSec float64             `json:"sustainableGoodputReqPerSec"`
	SustainableGoodputTokPerSec float64             `json:"sustainableGoodputTokPerSec"`
	KneeTTFTP50Ms               float64             `json:"kneeTtftP50Ms"`
	KneeTTFTP95Ms               float64             `json:"kneeTtftP95Ms"`
	KneeTPOTP50Ms               float64             `json:"kneeTpotP50Ms"`
	KneeTPOTP95Ms               float64             `json:"kneeTpotP95Ms"`
	AvgInputTokens              float64             `json:"avgInputTokens"`
	AvgOutputTokens             float64             `json:"avgOutputTokens"`
}

// LevelByConcurrency finds the summary matching a specific concurrency value.
func (s SweepSummary) LevelByConcurrency(c int) (LevelSummary, bool) {
	for _, lvl := range s.Levels {
		if lvl.Concurrency == c {
			return lvl, true
		}
	}
	return LevelSummary{}, false
}

// Percentile computes the exact p-th percentile (0 <= p <= 100) using linear interpolation (NIST R-7).
// It does not mutate the input slice.
func Percentile(values []float64, p float64) float64 {
	n := len(values)
	if n == 0 {
		return 0
	}
	sorted := make([]float64, n)
	copy(sorted, values)
	sort.Float64s(sorted)
	return percentileSorted(sorted, p)
}

func percentileSorted(sorted []float64, p float64) float64 {
	n := len(sorted)
	if n == 0 {
		return 0
	}
	if p <= 0 {
		return sorted[0]
	}
	if p >= 100 {
		return sorted[n-1]
	}
	rank := (p / 100.0) * float64(n-1)
	lo := int(math.Floor(rank))
	hi := int(math.Ceil(rank))
	if lo == hi {
		return sorted[lo]
	}
	weight := rank - float64(lo)
	return sorted[lo]*(1-weight) + sorted[hi]*weight
}

// ComputePercentiles computes Min, Mean, P50, P90, P95, P99, and Max on a copy of values.
func ComputePercentiles(values []float64) Percentiles {
	n := len(values)
	if n == 0 {
		return Percentiles{}
	}
	sorted := make([]float64, n)
	copy(sorted, values)
	sort.Float64s(sorted)

	sum := 0.0
	for _, v := range sorted {
		sum += v
	}
	return Percentiles{
		Min:  round2(sorted[0]),
		Mean: round2(sum / float64(n)),
		P50:  round2(percentileSorted(sorted, 50)),
		P90:  round2(percentileSorted(sorted, 90)),
		P95:  round2(percentileSorted(sorted, 95)),
		P99:  round2(percentileSorted(sorted, 99)),
		Max:  round2(sorted[n-1]),
	}
}

// Aggregate computes per-level summaries and sweep-wide knee-of-the-curve analytics.
func Aggregate(rawLevels []runner.LevelRawResult, slo workload.SLOTargets) SweepSummary {
	levels := make([]LevelSummary, 0, len(rawLevels))
	var (
		totalSuccess      int
		sumInputTokens    float64
		sumOutputTokens   float64
		maxSLOConc        int
		firstViolConc     int
		kneeLevel         *LevelSummary
		peakGoodputRPS    float64
		peakGoodputTokSec float64
	)

	for _, raw := range rawLevels {
		lvl := aggregateLevel(raw, slo)
		levels = append(levels, lvl)

		if lvl.SuccessRequests > 0 {
			totalSuccess += lvl.SuccessRequests
			sumInputTokens += lvl.AvgInputTokens * float64(lvl.SuccessRequests)
			sumOutputTokens += lvl.AvgOutputTokens * float64(lvl.SuccessRequests)
		}
	}

	sort.Slice(levels, func(i, j int) bool {
		return levels[i].Concurrency < levels[j].Concurrency
	})

	for i := range levels {
		lvl := &levels[i]
		if lvl.LevelSLOPass {
			if lvl.Concurrency >= maxSLOConc {
				maxSLOConc = lvl.Concurrency
				kneeLevel = lvl
			}
			if lvl.GoodputReqPerSec > peakGoodputRPS {
				peakGoodputRPS = lvl.GoodputReqPerSec
				peakGoodputTokSec = lvl.GoodputOutputTokPerSec
			}
		} else if firstViolConc == 0 {
			firstViolConc = lvl.Concurrency
		}
	}

	summary := SweepSummary{
		SLOTargets:                slo,
		Levels:                    levels,
		MaxSLOConcurrency:         maxSLOConc,
		FirstViolationConcurrency: firstViolConc,
	}

	if kneeLevel != nil {
		// Use the knee's sustainable goodput (or peak compliant goodput if concurrency saturation peaked slightly earlier).
		summary.SustainableGoodputReqPerSec = round2(math.Max(kneeLevel.GoodputReqPerSec, peakGoodputRPS))
		summary.SustainableGoodputTokPerSec = round2(math.Max(kneeLevel.GoodputOutputTokPerSec, peakGoodputTokSec))
		summary.KneeTTFTP50Ms = kneeLevel.TTFT.P50
		summary.KneeTTFTP95Ms = kneeLevel.TTFT.P95
		summary.KneeTPOTP50Ms = kneeLevel.TPOT.P50
		summary.KneeTPOTP95Ms = kneeLevel.TPOT.P95
	}
	if totalSuccess > 0 {
		summary.AvgInputTokens = round2(sumInputTokens / float64(totalSuccess))
		summary.AvgOutputTokens = round2(sumOutputTokens / float64(totalSuccess))
	}
	return summary
}

func aggregateLevel(raw runner.LevelRawResult, slo workload.SLOTargets) LevelSummary {
	total := len(raw.Requests)
	durSec := raw.Duration.Seconds()
	if durSec <= 0 {
		durSec = 0.001
	}

	var (
		successCount int
		errorCount   int
		sloPassCount int
		totalOutTok  int
		goodOutTok   int
		sumInTok     int
		ttfts        []float64
		tpots        []float64
		itls         []float64
		e2es         []float64
	)

	for _, req := range raw.Requests {
		if req.Error != "" || req.StatusCode < 200 || req.StatusCode >= 300 {
			errorCount++
			continue
		}
		successCount++
		sumInTok += req.InputTokens
		totalOutTok += req.OutputTokens
		ttfts = append(ttfts, req.TTFTMs)
		tpots = append(tpots, req.TPOTMs)
		e2es = append(e2es, req.E2EMs)
		itls = append(itls, req.InterTokenLatenciesMs...)
		if req.SLOPass {
			sloPassCount++
			goodOutTok += req.OutputTokens
		}
	}

	ttftP := ComputePercentiles(ttfts)
	tpotP := ComputePercentiles(tpots)
	itlP := ComputePercentiles(itls)
	e2eP := ComputePercentiles(e2es)

	errRate := 0.0
	sloAttainment := 0.0
	if total > 0 {
		errRate = (float64(errorCount) / float64(total)) * 100.0
		sloAttainment = (float64(sloPassCount) / float64(total)) * 100.0
	}

	avgIn := 0.0
	avgOut := 0.0
	if successCount > 0 {
		avgIn = float64(sumInTok) / float64(successCount)
		avgOut = float64(totalOutTok) / float64(successCount)
	}

	var breaches []string
	if successCount == 0 {
		breaches = append(breaches, "100% request failures")
	} else {
		if errRate > 1.0 {
			breaches = append(breaches, fmt.Sprintf("Error rate %.1f%% > 1.0%%", errRate))
		}
		if ttftP.P95 > slo.TTFTMs {
			breaches = append(breaches, fmt.Sprintf("TTFT P95 %.1fms > %.0fms", ttftP.P95, slo.TTFTMs))
		}
		if tpotP.P95 > slo.TPOTMs {
			breaches = append(breaches, fmt.Sprintf("TPOT P95 %.1fms > %.0fms", tpotP.P95, slo.TPOTMs))
		}
		if slo.E2EMs > 0 && e2eP.P95 > slo.E2EMs {
			breaches = append(breaches, fmt.Sprintf("E2E P95 %.1fms > %.0fms", e2eP.P95, slo.E2EMs))
		}
	}

	return LevelSummary{
		Concurrency:            raw.Concurrency,
		TotalRequests:          total,
		SuccessRequests:        successCount,
		ErrorRequests:          errorCount,
		ErrorRatePct:           round2(errRate),
		SLOPassRequests:        sloPassCount,
		SLOAttainmentPct:       round2(sloAttainment),
		DurationSec:            round3(durSec),
		TotalReqPerSec:         round2(float64(successCount) / durSec),
		GoodputReqPerSec:       round2(float64(sloPassCount) / durSec),
		TotalOutputTokPerSec:   round2(float64(totalOutTok) / durSec),
		GoodputOutputTokPerSec: round2(float64(goodOutTok) / durSec),
		AvgInputTokens:         round2(avgIn),
		AvgOutputTokens:        round2(avgOut),
		TTFT:                   ttftP,
		TPOT:                   tpotP,
		ITL:                    itlP,
		E2E:                    e2eP,
		LevelSLOPass:           len(breaches) == 0,
		BreachReasons:          breaches,
	}
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}

func round3(v float64) float64 {
	return math.Round(v*1000) / 1000
}
