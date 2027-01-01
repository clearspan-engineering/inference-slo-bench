package report

import (
	"fmt"
	"os"
	"strings"

	"github.com/clearspan-engineering/inference-slo-bench/internal/economics"
)

type ansiPalette struct {
	reset  string
	bold   string
	dim    string
	cyan   string
	green  string
	yellow string
	red    string
}

func palette(useColor bool) ansiPalette {
	if !useColor {
		return ansiPalette{}
	}
	return ansiPalette{
		reset:  "\033[0m",
		bold:   "\033[1m",
		dim:    "\033[2m",
		cyan:   "\033[36m",
		green:  "\033[32m",
		yellow: "\033[33m",
		red:    "\033[31m",
	}
}

// ShouldUseColor honors NO_COLOR and detects whether stdout is an interactive TTY.
func ShouldUseColor() bool {
	if _, ok := os.LookupEnv("NO_COLOR"); ok {
		return false
	}
	if strings.EqualFold(os.Getenv("TERM"), "dumb") {
		return false
	}
	info, err := os.Stdout.Stat()
	if err != nil {
		return false
	}
	return (info.Mode() & os.ModeCharDevice) != 0
}

// RenderTerminal formats the full benchmark & break-even summary as a crisp ANSI table report.
func RenderTerminal(r Report, useColor bool) string {
	p := palette(useColor)
	var b strings.Builder

	fmt.Fprintf(&b, "%s%sinference-slo-bench%s %s(%s)%s — LLM Streaming SLO & GPU Break-Even Report\n",
		p.bold, p.cyan, p.reset, p.dim, r.ToolVersion, p.reset)
	fmt.Fprintf(&b, "%s%s%s\n", p.dim, strings.Repeat("─", 96), p.reset)
	fmt.Fprintf(&b, "Mode: %-6s | Model: %s | Workload: %s\n", strings.ToUpper(r.Mode), r.Model, r.WorkloadProfile)
	fmt.Fprintf(&b, "Endpoint: %s\n", r.Endpoint)
	fmt.Fprintf(&b, "SLO Targets: TTFT P95 <= %.0fms | TPOT P95 <= %.0fms | E2E P95 <= %.0fms\n\n",
		r.Sweep.SLOTargets.TTFTMs, r.Sweep.SLOTargets.TPOTMs, r.Sweep.SLOTargets.E2EMs)

	// Section 1: Concurrency Sweep
	fmt.Fprintf(&b, "%s1. CONCURRENCY SWEEP & STREAMING GOODPUT%s\n", p.bold, p.reset)
	fmt.Fprintf(&b, "%-6s %5s %9s %9s %9s %9s %8s %9s %10s %8s %8s\n",
		"CONC", "REQS", "TTFT P50", "TTFT P95", "TPOT P50", "TPOT P95", "ITL P95", "E2E P95", "GOODPUT", "SLO %", "STATUS")
	fmt.Fprintf(&b, "%s%s%s\n", p.dim, strings.Repeat("─", 96), p.reset)

	for _, lvl := range r.Sweep.Levels {
		status := "PASS"
		color := p.green
		if !lvl.LevelSLOPass {
			status = "FAIL"
			color = p.red
		} else if lvl.Concurrency == r.Sweep.MaxSLOConcurrency {
			status = "KNEE*"
			color = p.cyan
		}
		fmt.Fprintf(&b, "%-6d %5d %7.1fms %7.1fms %7.1fms %7.1fms %6.1fms %7.0fms %7.2f/s %7.1f%% %s%-8s%s\n",
			lvl.Concurrency,
			lvl.TotalRequests,
			lvl.TTFT.P50,
			lvl.TTFT.P95,
			lvl.TPOT.P50,
			lvl.TPOT.P95,
			lvl.ITL.P95,
			lvl.E2E.P95,
			lvl.GoodputReqPerSec,
			lvl.SLOAttainmentPct,
			color, status, p.reset,
		)
	}
	fmt.Fprintln(&b)

	if r.Sweep.MaxSLOConcurrency > 0 {
		fmt.Fprintf(&b, "%sKnee of the Curve:%s Max SLO-Compliant Concurrency = %sC=%d%s (TTFT P95 %.1fms, TPOT P95 %.1fms, Measured Goodput %.2f req/s)\n",
			p.bold, p.reset, p.cyan, r.Sweep.MaxSLOConcurrency, p.reset,
			r.Sweep.KneeTTFTP95Ms, r.Sweep.KneeTPOTP95Ms, r.Sweep.SustainableGoodputReqPerSec)
		if r.Sweep.FirstViolationConcurrency > 0 {
			fmt.Fprintf(&b, "%sFirst SLO Breach:%s  C=%d\n", p.bold, p.reset, r.Sweep.FirstViolationConcurrency)
		}
	} else {
		fmt.Fprintf(&b, "%s%sSLO Breach:%s Zero concurrency levels satisfied the configured TTFT/TPOT/E2E SLO targets.\n",
			p.bold, p.red, p.reset)
	}
	if r.Economics.GoodputNote != "" {
		fmt.Fprintf(&b, "%sNote:%s %s\n", p.dim, p.reset, r.Economics.GoodputNote)
	}
	fmt.Fprintln(&b)

	// Section 2: Break-Even Economics Summary
	e := r.Economics
	rateLabel := "On-Demand"
	if e.UseSpotOrCUD {
		rateLabel = "Spot/CUD"
	}
	fmt.Fprintf(&b, "%s2. SELF-HOSTED GPU vs. FRONTIER API BREAK-EVEN (%s @ %s req/day)%s\n",
		p.bold, e.GPU.ID, formatIntComma(e.DailyRequests), p.reset)
	fmt.Fprintf(&b, "GPU: %s | Rate (%s): $%.2f/hr (%s/mo/replica) | Capacity: %s req/day/replica (%.2f RPS, %.1fx peak, %.1fx headroom, min %d HA)\n",
		e.GPU.Name, rateLabel, e.ActiveGPUHourlyUSD, formatUSD(e.ActiveReplicaMonthlyUSD),
		formatIntComma(e.CapacityPerReplicaDailyReqs), e.SustainableGoodputRPS, e.PeakToAvgRatio, e.HeadroomFactor, e.MinReplicas)
	fmt.Fprintf(&b, "Workload Token Shape: %.0f avg input + %.0f avg output tokens/req (%s tokens/mo at target volume)\n\n",
		e.AvgInputTokens, e.AvgOutputTokens, formatCompactTokens(e.MonthlyTokens))

	fmt.Fprintf(&b, "%-18s %9s %9s %11s %11s %13s %12s %s\n",
		"FRONTIER API", "$/1M IN", "$/1M OUT", "API/MO", "GPU/MO", "BREAK-EVEN/D", "BE TOK/MO", "VERDICT")
	fmt.Fprintf(&b, "%s%s%s\n", p.dim, strings.Repeat("─", 96), p.reset)
	for _, c := range e.APIComparisons {
		beDaily := "Unreachable"
		beTok := "—"
		if c.ActiveBreakEvenReachable {
			beDaily = formatIntComma(c.ActiveBreakEvenDailyReqs)
			beTok = formatCompactTokens(c.ActiveBreakEvenMonthlyTokens)
		}
		marker := ""
		if c.API.ID == e.TargetAPI.ID {
			marker = "*"
		}
		vColor := verdictColor(p, c.VerdictAtTarget)
		fmt.Fprintf(&b, "%-18s %9s %9s %11s %11s %13s %12s %s%s%s\n",
			c.API.ID+marker,
			fmt.Sprintf("$%.2f", c.API.InputPer1MUSD),
			fmt.Sprintf("$%.2f", c.API.OutputPer1MUSD),
			formatUSD(c.APIMonthlyAtTargetUSD),
			formatUSD(e.ActiveGPUMonthlyAtTarget),
			beDaily,
			beTok,
			vColor, c.VerdictAtTarget, p.reset,
		)
	}
	fmt.Fprintln(&b)

	// Section 3: Volume Scaling Curve
	fmt.Fprintf(&b, "%s3. MONTHLY COST CURVE ACROSS DAILY VOLUMES (Target API: %s)%s\n", p.bold, e.TargetAPI.Name, p.reset)
	fmt.Fprintf(&b, "%-10s %10s %9s %14s %14s %14s\n",
		"DAILY REQ", "MO TOKENS", "REPLICAS", "GPU ON-DEMAND", "GPU SPOT/CUD", strings.ToUpper(e.TargetAPI.ID))
	fmt.Fprintf(&b, "%s%s%s\n", p.dim, strings.Repeat("─", 78), p.reset)
	for _, pt := range e.VolumeCurve {
		fmt.Fprintf(&b, "%-10s %10s %9d %14s %14s %14s\n",
			formatCompactDaily(pt.DailyRequests),
			formatCompactTokens(pt.MonthlyTokens),
			pt.RequiredReplicas,
			formatUSD(pt.GPUOnDemandMonthly),
			formatUSD(pt.GPUSpotCUDMonthly),
			formatUSD(pt.TargetAPIMonthly),
		)
	}
	fmt.Fprintln(&b)

	// Executive Recommendation
	recColor := verdictColor(p, string(e.Recommendation))
	fmt.Fprintf(&b, "%sRECOMMENDATION:%s %s%s%s\n", p.bold, p.reset, recColor, e.Recommendation, p.reset)
	fmt.Fprintf(&b, "Effective Unit Cost @ %s req/day: GPU $%.2f / 1M tokens vs. %s $%.2f / 1M tokens\n",
		formatIntComma(e.DailyRequests), e.GPUEffectivePer1MTokensUSD, e.TargetAPI.Name, e.APIEffectivePer1MTokensUSD)
	fmt.Fprintf(&b, "Rationale: %s\n", e.RecommendationRationale)

	return b.String()
}

func verdictColor(p ansiPalette, verdict string) string {
	switch economics.Recommendation(verdict) {
	case economics.RecommendSelfHostGPU:
		return p.green
	case economics.RecommendHybridSpillover:
		return p.yellow
	default:
		return p.cyan
	}
}
