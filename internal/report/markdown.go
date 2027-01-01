package report

import (
	"fmt"
	"strings"
)

// RenderMarkdown produces an executive architecture decision report suitable for RFCs and GitHub PRs.
func RenderMarkdown(r Report) string {
	var b strings.Builder
	e := r.Economics
	rateLabel := "On-Demand"
	if e.UseSpotOrCUD {
		rateLabel = "Spot/CUD"
	}

	fmt.Fprintf(&b, "# LLM Inference SLO & GPU Break-Even Report\n\n")
	fmt.Fprintf(&b, "**Recommendation:** `%s` — %s\n\n", e.Recommendation, e.RecommendationRationale)

	fmt.Fprintf(&b, "## Run Metadata\n\n")
	fmt.Fprintf(&b, "| Parameter | Value |\n|---|---|\n")
	fmt.Fprintf(&b, "| Mode | `%s` |\n", r.Mode)
	fmt.Fprintf(&b, "| Model | `%s` |\n", r.Model)
	fmt.Fprintf(&b, "| Endpoint | `%s` |\n", r.Endpoint)
	fmt.Fprintf(&b, "| Workload Profile | `%s` (avg %.0f input / %.0f output tokens) |\n", r.WorkloadProfile, e.AvgInputTokens, e.AvgOutputTokens)
	fmt.Fprintf(&b, "| SLO Targets | TTFT P95 `<= %.0fms`, TPOT P95 `<= %.0fms`, E2E P95 `<= %.0fms` |\n",
		r.Sweep.SLOTargets.TTFTMs, r.Sweep.SLOTargets.TPOTMs, r.Sweep.SLOTargets.E2EMs)
	fmt.Fprintf(&b, "| GPU Preset | `%s` — %s (%s `$%.2f/hr` / `%s/mo`) |\n",
		e.GPU.ID, e.GPU.Name, rateLabel, e.ActiveGPUHourlyUSD, formatUSD(e.ActiveReplicaMonthlyUSD))
	fmt.Fprintf(&b, "| Target Volume | `%s req/day` (`%s tokens/mo`) vs. `%s` |\n\n",
		formatIntComma(e.DailyRequests), formatCompactTokens(e.MonthlyTokens), e.TargetAPI.Name)

	fmt.Fprintf(&b, "## 1. Concurrency Sweep & Streaming Goodput\n\n")
	fmt.Fprintf(&b, "| Concurrency | Reqs | TTFT P50 | TTFT P95 | TPOT P50 | TPOT P95 | ITL P95 | E2E P95 | Goodput (req/s) | SLO Pass | Status |\n")
	fmt.Fprintf(&b, "|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---|\n")
	for _, lvl := range r.Sweep.Levels {
		status := "PASS"
		if !lvl.LevelSLOPass {
			status = "FAIL (" + strings.Join(lvl.BreachReasons, "; ") + ")"
		} else if lvl.Concurrency == r.Sweep.MaxSLOConcurrency {
			status = "**KNEE (Max SLO)**"
		}
		fmt.Fprintf(&b, "| %d | %d | %.1fms | %.1fms | %.1fms | %.1fms | %.1fms | %.0fms | %.2f | %.1f%% | %s |\n",
			lvl.Concurrency, lvl.TotalRequests,
			lvl.TTFT.P50, lvl.TTFT.P95,
			lvl.TPOT.P50, lvl.TPOT.P95,
			lvl.ITL.P95, lvl.E2E.P95,
			lvl.GoodputReqPerSec, lvl.SLOAttainmentPct, status,
		)
	}
	fmt.Fprintln(&b)

	if r.Sweep.MaxSLOConcurrency > 0 {
		fmt.Fprintf(&b, "- **Knee of the Curve:** `C=%d` (TTFT P95 `%.1fms`, TPOT P95 `%.1fms`, Measured Goodput `%.2f req/s`)\n",
			r.Sweep.MaxSLOConcurrency, r.Sweep.KneeTTFTP95Ms, r.Sweep.KneeTPOTP95Ms, r.Sweep.SustainableGoodputReqPerSec)
	} else {
		fmt.Fprintf(&b, "- **Knee of the Curve:** None — every tested concurrency level breached latency SLOs.\n")
	}
	if e.GoodputNote != "" {
		fmt.Fprintf(&b, "- **Sizing Note:** %s\n", e.GoodputNote)
	}
	fmt.Fprintln(&b)

	fmt.Fprintf(&b, "## 2. Frontier API Break-Even Matrix (`%s`)\n\n", e.GPU.ID)
	fmt.Fprintf(&b, "Replica sizing assumes `%.2f req/s` sustainable SLO goodput per replica, `%.1fx` diurnal peak-to-average ratio, `%.1fx` HA/burst headroom (`%s req/day/replica`), and minimum `%d` replicas.\n\n",
		e.SustainableGoodputRPS, e.PeakToAvgRatio, e.HeadroomFactor, formatIntComma(e.CapacityPerReplicaDailyReqs), e.MinReplicas)

	fmt.Fprintf(&b, "| Frontier API | Input $/1M | Output $/1M | API Monthly (@ %s/d) | GPU Monthly (%d rep) | Break-Even (On-Demand) | Break-Even (Spot/CUD) | Break-Even Tokens/Mo | Verdict |\n",
		formatCompactDaily(e.DailyRequests), e.RequiredReplicasAtTarget)
	fmt.Fprintf(&b, "|---|---:|---:|---:|---:|---:|---:|---:|---|\n")
	for _, c := range e.APIComparisons {
		beOnDem := "Unreachable"
		if c.BreakEvenReachableOnDemand {
			beOnDem = formatIntComma(c.BreakEvenDailyReqsOnDemand) + "/d"
		}
		beSpot := "Unreachable"
		if c.BreakEvenReachableSpotCUD {
			beSpot = formatIntComma(c.BreakEvenDailyReqsSpotCUD) + "/d"
		}
		beTok := "—"
		if c.ActiveBreakEvenReachable {
			beTok = formatCompactTokens(c.ActiveBreakEvenMonthlyTokens)
		}
		name := c.API.Name
		if c.API.ID == e.TargetAPI.ID {
			name = "**" + name + "**"
		}
		fmt.Fprintf(&b, "| %s | $%.2f | $%.2f | %s | %s | %s | %s | %s | `%s` |\n",
			name, c.API.InputPer1MUSD, c.API.OutputPer1MUSD,
			formatUSD(c.APIMonthlyAtTargetUSD), formatUSD(e.ActiveGPUMonthlyAtTarget),
			beOnDem, beSpot, beTok, c.VerdictAtTarget,
		)
	}
	fmt.Fprintln(&b)

	fmt.Fprintf(&b, "## 3. Monthly Cost Curve Across Daily Volumes\n\n")
	fmt.Fprintf(&b, "| Daily Requests | Monthly Tokens | Replicas | GPU On-Demand | GPU Spot/CUD | %s |\n", e.TargetAPI.Name)
	fmt.Fprintf(&b, "|---:|---:|---:|---:|---:|---:|\n")
	for _, pt := range e.VolumeCurve {
		fmt.Fprintf(&b, "| %s | %s | %d | %s | %s | %s |\n",
			formatIntComma(pt.DailyRequests),
			formatCompactTokens(pt.MonthlyTokens),
			pt.RequiredReplicas,
			formatUSD(pt.GPUOnDemandMonthly),
			formatUSD(pt.GPUSpotCUDMonthly),
			formatUSD(pt.TargetAPIMonthly),
		)
	}
	fmt.Fprintln(&b)

	fmt.Fprintf(&b, "## 4. Effective Unit Economics (@ `%s req/day`)\n\n", formatIntComma(e.DailyRequests))
	fmt.Fprintf(&b, "- **Self-Hosted GPU Effective Cost:** `$%.2f / 1M total tokens` (`%s/mo`, `%d` replicas)\n",
		e.GPUEffectivePer1MTokensUSD, formatUSD(e.ActiveGPUMonthlyAtTarget), e.RequiredReplicasAtTarget)
	fmt.Fprintf(&b, "- **%s Effective Cost:** `$%.2f / 1M total tokens` (`%s/mo`)\n",
		e.TargetAPI.Name, e.APIEffectivePer1MTokensUSD, formatUSD(e.TargetAPIMonthlyAtTarget))
	fmt.Fprintf(&b, "- **Projected Monthly Delta:** `%s/mo` (`%s/yr`)\n",
		formatUSD(e.MonthlySavingsUSD), formatUSD(e.AnnualSavingsUSD))

	return b.String()
}
