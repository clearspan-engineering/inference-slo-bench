package report

import (
	"fmt"
	"math"
	"strings"

	"github.com/clearspan-engineering/inference-slo-bench/internal/economics"
)

// RenderSVG generates a clean, dark-themed standalone SVG chart containing:
//  1. Left panel: Latency (P95 TTFT) & Goodput vs. Concurrency with SLO threshold & knee highlight.
//  2. Right panel: Monthly Cost vs. Daily Request Volume (GPU Step Function vs. Frontier API Linear Lines).
func RenderSVG(r Report) string {
	const (
		width  = 1280
		height = 640
	)
	var b strings.Builder

	fmt.Fprintf(&b, `<?xml version="1.0" encoding="UTF-8"?>`+"\n")
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" width="%d" height="%d" viewBox="0 0 %d %d" role="img" aria-label="LLM Streaming SLO and GPU Break-Even Chart">`+"\n",
		width, height, width, height)

	// Styles & Gradients
	b.WriteString(`  <defs>
    <linearGradient id="bgGrad" x1="0" y1="0" x2="1" y2="1">
      <stop offset="0%" stop-color="#0b1020"/>
      <stop offset="100%" stop-color="#111827"/>
    </linearGradient>
    <linearGradient id="barGrad" x1="0" y1="0" x2="0" y2="1">
      <stop offset="0%" stop-color="#10b981" stop-opacity="0.55"/>
      <stop offset="100%" stop-color="#10b981" stop-opacity="0.12"/>
    </linearGradient>
  </defs>
  <style>
    .font { font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, Helvetica, Arial, sans-serif; }
    .mono { font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace; }
    .title { fill: #f8fafc; font-size: 20px; font-weight: 700; }
    .subtitle { fill: #94a3b8; font-size: 12px; }
    .panel-title { fill: #e2e8f0; font-size: 14px; font-weight: 600; }
    .axis-label { fill: #94a3b8; font-size: 11px; }
    .tick { fill: #94a3b8; font-size: 10px; }
    .grid { stroke: #1e293b; stroke-width: 1; }
    .axis { stroke: #334155; stroke-width: 1.2; }
    .legend { fill: #cbd5e1; font-size: 11px; }
    .badge-text { fill: #0b1020; font-size: 11px; font-weight: 700; }
  </style>
`)

	// Background
	fmt.Fprintf(&b, `  <rect width="%d" height="%d" fill="url(#bgGrad)" rx="12"/>`+"\n", width, height)

	// Header
	fmt.Fprintf(&b, `  <text x="32" y="38" class="font title">inference-slo-bench — Streaming SLO &amp; GPU Break-Even Analysis</text>`+"\n")
	metaLine := fmt.Sprintf("Model: %s  |  Workload: %s  |  GPU: %s  |  Target: %s req/day vs %s",
		r.Model, r.WorkloadProfile, r.Economics.GPU.ID, formatIntComma(r.Economics.DailyRequests), r.Economics.TargetAPI.Name)
	fmt.Fprintf(&b, `  <text x="32" y="58" class="font subtitle">%s</text>`+"\n", xmlEscape(metaLine))

	// Recommendation badge (top-right)
	badgeFill := "#38bdf8"
	switch r.Economics.Recommendation {
	case economics.RecommendSelfHostGPU:
		badgeFill = "#10b981"
	case economics.RecommendHybridSpillover:
		badgeFill = "#f59e0b"
	}
	fmt.Fprintf(&b, `  <rect x="1030" y="20" width="218" height="32" rx="16" fill="%s"/>`+"\n", badgeFill)
	fmt.Fprintf(&b, `  <text x="1139" y="40" text-anchor="middle" class="mono badge-text">%s</text>`+"\n",
		xmlEscape(string(r.Economics.Recommendation)))

	// Left & Right panel containers
	b.WriteString(`  <rect x="24" y="78" width="604" height="516" rx="10" fill="#0f172a" stroke="#1e293b" stroke-width="1"/>` + "\n")
	b.WriteString(`  <rect x="652" y="78" width="604" height="516" rx="10" fill="#0f172a" stroke="#1e293b" stroke-width="1"/>` + "\n")

	renderLeftLatencyPanel(&b, r)
	renderRightEconomicsPanel(&b, r)

	// Footer
	footerLeft := fmt.Sprintf("SLO Targets: TTFT P95 <= %.0fms, TPOT P95 <= %.0fms, E2E P95 <= %.0fms  |  Generated %s",
		r.Sweep.SLOTargets.TTFTMs, r.Sweep.SLOTargets.TPOTMs, r.Sweep.SLOTargets.E2EMs, r.GeneratedAt)
	fmt.Fprintf(&b, `  <text x="32" y="618" class="font tick">%s</text>`+"\n", xmlEscape(footerLeft))
	fmt.Fprintf(&b, `  <text x="1248" y="618" text-anchor="end" class="font tick">inference-slo-bench • Clearspan Engineering</text>`+"\n")

	b.WriteString("</svg>\n")
	return b.String()
}

func renderLeftLatencyPanel(b *strings.Builder, r Report) {
	const (
		px = 92.0
		py = 148.0
		pw = 468.0
		ph = 352.0
	)
	b.WriteString(`  <text x="44" y="106" class="font panel-title">1. Latency (P95 TTFT) &amp; Goodput vs. Concurrency</text>` + "\n")
	b.WriteString(`  <text x="44" y="124" class="font subtitle">Left axis: P95 TTFT (ms) with SLO limit  |  Right axis: SLO Goodput (req/s)</text>` + "\n")

	levels := r.Sweep.Levels
	if len(levels) == 0 {
		b.WriteString(`  <text x="326" y="320" text-anchor="middle" class="font subtitle">No concurrency sweep data available</text>` + "\n")
		return
	}

	maxTTFT := r.Sweep.SLOTargets.TTFTMs * 1.25
	maxGoodput := 1.0
	for _, l := range levels {
		if l.TTFT.P95 > maxTTFT {
			maxTTFT = l.TTFT.P95
		}
		if l.GoodputReqPerSec > maxGoodput {
			maxGoodput = l.GoodputReqPerSec
		}
	}
	maxTTFT = niceCeil(maxTTFT * 1.12)
	maxGoodput = niceCeil(maxGoodput * 1.25)

	// Horizontal grid + Left/Right Y ticks
	for i := 0; i <= 4; i++ {
		frac := float64(i) / 4.0
		y := py + ph - frac*ph
		fmt.Fprintf(b, `  <line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" class="grid"/>`+"\n", px, y, px+pw, y)
		fmt.Fprintf(b, `  <text x="%.1f" y="%.1f" text-anchor="end" class="mono tick">%.0fms</text>`+"\n", px-8, y+4, frac*maxTTFT)
		fmt.Fprintf(b, `  <text x="%.1f" y="%.1f" text-anchor="start" class="mono tick">%.1f/s</text>`+"\n", px+pw+8, y+4, frac*maxGoodput)
	}

	// Axes
	fmt.Fprintf(b, `  <line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" class="axis"/>`+"\n", px, py, px, py+ph)
	fmt.Fprintf(b, `  <line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" class="axis"/>`+"\n", px, py+ph, px+pw, py+ph)
	fmt.Fprintf(b, `  <line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" class="axis"/>`+"\n", px+pw, py, px+pw, py+ph)

	// X positions evenly spaced across tested concurrency levels
	stepX := pw / float64(len(levels))
	xForIdx := func(i int) float64 {
		return px + stepX*(float64(i)+0.5)
	}
	yForTTFT := func(ms float64) float64 {
		return py + ph - (ms/maxTTFT)*ph
	}
	yForGoodput := func(rps float64) float64 {
		return py + ph - (rps/maxGoodput)*ph
	}

	// Goodput bars
	barW := math.Min(46.0, stepX*0.52)
	for i, l := range levels {
		cx := xForIdx(i)
		barTop := yForGoodput(l.GoodputReqPerSec)
		barH := (py + ph) - barTop
		if barH < 1 {
			barH = 1
		}
		fmt.Fprintf(b, `  <rect x="%.1f" y="%.1f" width="%.1f" height="%.1f" rx="3" fill="url(#barGrad)" stroke="#10b981" stroke-opacity="0.5"/>`+"\n",
			cx-barW/2, barTop, barW, barH)

		// X tick label
		fmt.Fprintf(b, `  <text x="%.1f" y="%.1f" text-anchor="middle" class="mono tick">C=%d</text>`+"\n", cx, py+ph+18, l.Concurrency)

		// Knee vertical highlight
		if l.Concurrency == r.Sweep.MaxSLOConcurrency && r.Sweep.MaxSLOConcurrency > 0 {
			fmt.Fprintf(b, `  <line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="#38bdf8" stroke-width="1.5" stroke-dasharray="4,4"/>`+"\n",
				cx, py, cx, py+ph)
			fmt.Fprintf(b, `  <text x="%.1f" y="%.1f" text-anchor="middle" class="mono tick" fill="#38bdf8">KNEE (C=%d)</text>`+"\n",
				cx, py-6, l.Concurrency)
		}
	}

	// SLO TTFT horizontal threshold line
	sloY := yForTTFT(r.Sweep.SLOTargets.TTFTMs)
	if sloY >= py && sloY <= py+ph {
		fmt.Fprintf(b, `  <line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="#f59e0b" stroke-width="1.6" stroke-dasharray="6,4"/>`+"\n",
			px, sloY, px+pw, sloY)
		fmt.Fprintf(b, `  <text x="%.1f" y="%.1f" text-anchor="end" class="mono tick" fill="#f59e0b">TTFT SLO (%.0fms)</text>`+"\n",
			px+pw-6, sloY-6, r.Sweep.SLOTargets.TTFTMs)
	}

	// P95 TTFT polyline + markers
	var pts []string
	for i, l := range levels {
		pts = append(pts, fmt.Sprintf("%.1f,%.1f", xForIdx(i), yForTTFT(l.TTFT.P95)))
	}
	fmt.Fprintf(b, `  <polyline fill="none" stroke="#f43f5e" stroke-width="2.6" points="%s"/>`+"\n", strings.Join(pts, " "))
	for i, l := range levels {
		cx := xForIdx(i)
		cy := yForTTFT(l.TTFT.P95)
		fill := "#38bdf8"
		if !l.LevelSLOPass {
			fill = "#f43f5e"
		}
		fmt.Fprintf(b, `  <circle cx="%.1f" cy="%.1f" r="4.5" fill="%s" stroke="#0f172a" stroke-width="1.5"/>`+"\n", cx, cy, fill)
		labelY := cy - 10
		if labelY < py+12 {
			labelY = cy + 16
		}
		fmt.Fprintf(b, `  <text x="%.1f" y="%.1f" text-anchor="middle" class="mono tick" fill="#f8fafc">%.0f</text>`+"\n", cx, labelY, l.TTFT.P95)
	}

	// Axis title & Legend
	fmt.Fprintf(b, `  <text x="%.1f" y="%.1f" text-anchor="middle" class="font axis-label">Concurrency Level (Active In-Flight Requests)</text>`+"\n", px+pw/2, py+ph+38)

	legY := py + ph + 62
	fmt.Fprintf(b, `  <line x1="56" y1="%.1f" x2="76" y2="%.1f" stroke="#f43f5e" stroke-width="2.6"/>`+"\n", legY-4, legY-4)
	fmt.Fprintf(b, `  <text x="82" y="%.1f" class="font legend">P95 TTFT (ms)</text>`+"\n", legY)
	fmt.Fprintf(b, `  <rect x="190" y="%.1f" width="14" height="10" rx="2" fill="#10b981" fill-opacity="0.55"/>`+"\n", legY-9)
	fmt.Fprintf(b, `  <text x="210" y="%.1f" class="font legend">SLO Goodput (req/s)</text>`+"\n", legY)
	fmt.Fprintf(b, `  <line x1="355" y1="%.1f" x2="375" y2="%.1f" stroke="#f59e0b" stroke-width="1.6" stroke-dasharray="5,3"/>`+"\n", legY-4, legY-4)
	fmt.Fprintf(b, `  <text x="381" y="%.1f" class="font legend">TTFT SLO Limit</text>`+"\n", legY)
}

func renderRightEconomicsPanel(b *strings.Builder, r Report) {
	const (
		px = 736.0
		py = 148.0
		pw = 492.0
		ph = 352.0
	)
	e := r.Economics
	b.WriteString(`  <text x="672" y="106" class="font panel-title">2. Monthly Cost vs. Daily Volume (Break-Even Curve)</text>` + "\n")
	fmt.Fprintf(b, `  <text x="672" y="124" class="font subtitle">Self-hosted %s (step replicas) vs. Frontier APIs (linear token spend)</text>`+"\n",
		xmlEscape(e.GPU.ID))

	curve := e.VolumeCurve
	if len(curve) == 0 {
		b.WriteString(`  <text x="954" y="320" text-anchor="middle" class="font subtitle">No economics volume curve data available</text>` + "\n")
		return
	}

	// Pick up to 2 comparison APIs to plot cleanly alongside the target API.
	plotAPIs := []string{e.TargetAPI.ID}
	for _, candidate := range []string{"claude-sonnet", "gpt-4o", "gemini-2.5-pro", "gemini-2.5-flash"} {
		if len(plotAPIs) >= 3 {
			break
		}
		if candidate == e.TargetAPI.ID {
			continue
		}
		if _, ok := curve[0].APIMonthlyByID[candidate]; ok {
			plotAPIs = append(plotAPIs, candidate)
		}
	}

	// Determine Y scale using log10 or clean linear cap?
	// Across 1k -> 1M daily requests (3 orders of magnitude), a log10 Y-axis makes BOTH $2k break-even
	// AND $200k scale clearly visible without squishing the lower crossover onto the X-axis!
	minCost := math.MaxFloat64
	maxCost := 0.0
	consider := func(v float64) {
		if v <= 0 {
			return
		}
		if v < minCost {
			minCost = v
		}
		if v > maxCost {
			maxCost = v
		}
	}
	for _, pt := range curve {
		consider(pt.GPUOnDemandMonthly)
		consider(pt.GPUSpotCUDMonthly)
		for _, id := range plotAPIs {
			consider(pt.APIMonthlyByID[id])
		}
	}
	if maxCost <= 0 {
		maxCost = 10000
	}
	if minCost >= maxCost || minCost == math.MaxFloat64 {
		minCost = 100
	}
	logMin := math.Floor(math.Log10(math.Max(100, minCost)))
	logMax := math.Ceil(math.Log10(maxCost * 1.15))
	if logMax <= logMin {
		logMax = logMin + 1
	}

	yForCost := func(usd float64) float64 {
		if usd <= 0 {
			return py + ph
		}
		lv := math.Log10(usd)
		if lv < logMin {
			lv = logMin
		}
		if lv > logMax {
			lv = logMax
		}
		frac := (lv - logMin) / (logMax - logMin)
		return py + ph - frac*ph
	}

	// Horizontal log-decade grid lines
	for exp := int(logMin); exp <= int(logMax); exp++ {
		val := math.Pow10(exp)
		y := yForCost(val)
		fmt.Fprintf(b, `  <line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" class="grid"/>`+"\n", px, y, px+pw, y)
		fmt.Fprintf(b, `  <text x="%.1f" y="%.1f" text-anchor="end" class="mono tick">%s</text>`+"\n", px-8, y+4, formatShortUSD(val))
	}

	// Axes
	fmt.Fprintf(b, `  <line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" class="axis"/>`+"\n", px, py, px, py+ph)
	fmt.Fprintf(b, `  <line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" class="axis"/>`+"\n", px, py+ph, px+pw, py+ph)

	// Log10 X-scale across daily requests (1k .. 1M) so break-even & target daily volume map continuously!
	xMinLog := math.Log10(float64(curve[0].DailyRequests))
	xMaxLog := math.Log10(float64(curve[len(curve)-1].DailyRequests))
	xForDaily := func(d float64) float64 {
		if d <= 0 {
			return px
		}
		ld := math.Log10(d)
		if ld < xMinLog {
			ld = xMinLog
		}
		if ld > xMaxLog {
			ld = xMaxLog
		}
		return px + ((ld-xMinLog)/(xMaxLog-xMinLog))*pw
	}

	// Vertical grid lines & X ticks for standard daily volumes
	for _, pt := range curve {
		x := xForDaily(float64(pt.DailyRequests))
		fmt.Fprintf(b, `  <line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" class="grid"/>`+"\n", x, py, x, py+ph)
		fmt.Fprintf(b, `  <text x="%.1f" y="%.1f" text-anchor="middle" class="mono tick">%s</text>`+"\n", x, py+ph+18, formatCompactDaily(pt.DailyRequests))
	}

	// Plot Frontier API curves (smooth across log-log coordinates)
	apiColors := []string{"#f59e0b", "#a78bfa", "#64748b"}
	for idx, apiID := range plotAPIs {
		var pts []string
		for _, pt := range curve {
			cost := pt.APIMonthlyByID[apiID]
			if cost <= 0 {
				continue
			}
			pts = append(pts, fmt.Sprintf("%.1f,%.1f", xForDaily(float64(pt.DailyRequests)), yForCost(cost)))
		}
		strokeW := 2.4
		dash := ""
		if idx > 0 {
			strokeW = 1.6
			dash = ` stroke-dasharray="4,3"`
		}
		if len(pts) > 1 {
			fmt.Fprintf(b, `  <polyline fill="none" stroke="%s" stroke-width="%.1f"%s points="%s"/>`+"\n",
				apiColors[idx%len(apiColors)], strokeW, dash, strings.Join(pts, " "))
		}
	}

	// Plot Self-Hosted GPU Step Functions (sampled densely along log-X to show crisp replica steps!)
	if e.CapacityPerReplicaDailyReqs > 0 {
		onDemPts := buildGPUStepPoints(e, false, xMinLog, xMaxLog, xForDaily, yForCost)
		spotPts := buildGPUStepPoints(e, true, xMinLog, xMaxLog, xForDaily, yForCost)
		if len(onDemPts) > 1 {
			fmt.Fprintf(b, `  <polyline fill="none" stroke="#38bdf8" stroke-width="2.6" points="%s"/>`+"\n", strings.Join(onDemPts, " "))
		}
		if len(spotPts) > 1 {
			fmt.Fprintf(b, `  <polyline fill="none" stroke="#10b981" stroke-width="2.0" stroke-dasharray="6,3" points="%s"/>`+"\n", strings.Join(spotPts, " "))
		}
	}

	// Highlight Target Daily Volume vertical line
	if e.DailyRequests >= curve[0].DailyRequests && e.DailyRequests <= curve[len(curve)-1].DailyRequests {
		tx := xForDaily(float64(e.DailyRequests))
		fmt.Fprintf(b, `  <line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="#e2e8f0" stroke-opacity="0.55" stroke-width="1.2" stroke-dasharray="3,3"/>`+"\n",
			tx, py, tx, py+ph)
		fmt.Fprintf(b, `  <text x="%.1f" y="%.1f" text-anchor="middle" class="mono tick" fill="#e2e8f0">Target (%s/d)</text>`+"\n",
			tx, py-6, formatCompactDaily(e.DailyRequests))
	}

	// Highlight Target API Break-Even Point marker
	if len(e.APIComparisons) > 0 {
		tc := e.APIComparisons[0]
		if tc.ActiveBreakEvenReachable && tc.ActiveBreakEvenDailyReqs >= curve[0].DailyRequests && tc.ActiveBreakEvenDailyReqs <= curve[len(curve)-1].DailyRequests {
			bx := xForDaily(float64(tc.ActiveBreakEvenDailyReqs))
			beCost := float64(tc.ActiveBreakEvenDailyReqs) * economics.DaysPerMonth * tc.CostPerRequestUSD
			by := yForCost(beCost)
			fmt.Fprintf(b, `  <circle cx="%.1f" cy="%.1f" r="5.5" fill="#10b981" stroke="#f8fafc" stroke-width="2"/>`+"\n", bx, by)
			labelX := bx + 8
			anchor := "start"
			if bx > px+pw-130 {
				labelX = bx - 8
				anchor = "end"
			}
			fmt.Fprintf(b, `  <text x="%.1f" y="%.1f" text-anchor="%s" class="mono tick" fill="#10b981">Break-Even %s/d</text>`+"\n",
				labelX, by+14, anchor, formatCompactDaily(tc.ActiveBreakEvenDailyReqs))
		}
	}

	// Axis Title & Legend
	fmt.Fprintf(b, `  <text x="%.1f" y="%.1f" text-anchor="middle" class="font axis-label">Daily Request Volume (Log Scale, req/day) — Monthly Cost (USD, Log Scale)</text>`+"\n", px+pw/2, py+ph+38)

	legY := py + ph + 62
	fmt.Fprintf(b, `  <line x1="680" y1="%.1f" x2="700" y2="%.1f" stroke="#38bdf8" stroke-width="2.6"/>`+"\n", legY-4, legY-4)
	fmt.Fprintf(b, `  <text x="706" y="%.1f" class="font legend">GPU On-Demand</text>`+"\n", legY)

	fmt.Fprintf(b, `  <line x1="825" y1="%.1f" x2="845" y2="%.1f" stroke="#10b981" stroke-width="2.0" stroke-dasharray="5,3"/>`+"\n", legY-4, legY-4)
	fmt.Fprintf(b, `  <text x="851" y="%.1f" class="font legend">GPU Spot/CUD</text>`+"\n", legY)

	lx := 960.0
	for idx, apiID := range plotAPIs {
		if idx >= 2 {
			break
		}
		dash := ""
		if idx > 0 {
			dash = ` stroke-dasharray="4,3"`
		}
		fmt.Fprintf(b, `  <line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" stroke="%s" stroke-width="2.2"%s/>`+"\n",
			lx, legY-4, lx+18, legY-4, apiColors[idx], dash)
		fmt.Fprintf(b, `  <text x="%.1f" y="%.1f" class="font legend">%s</text>`+"\n", lx+24, legY, xmlEscape(apiID))
		lx += 132
	}
}

func buildGPUStepPoints(
	e economics.AnalysisReport,
	useSpot bool,
	xMinLog, xMaxLog float64,
	xForDaily func(float64) float64,
	yForCost func(float64) float64,
) []string {
	const samples = 120
	replicaCost := e.GPU.MonthlyCostUSD(useSpot)
	capDaily := float64(e.CapacityPerReplicaDailyReqs)
	if capDaily <= 0 || replicaCost <= 0 {
		return nil
	}

	pts := make([]string, 0, samples+16)
	prevReps := -1
	for i := 0; i <= samples; i++ {
		frac := float64(i) / float64(samples)
		daily := math.Pow(10, xMinLog+frac*(xMaxLog-xMinLog))
		reps := int(math.Ceil(daily / capDaily))
		if reps < e.MinReplicas {
			reps = e.MinReplicas
		}
		x := xForDaily(daily)
		if prevReps != -1 && reps != prevReps {
			// Insert vertical step transition point at previous replica height for crisp step geometry.
			pts = append(pts, fmt.Sprintf("%.1f,%.1f", x, yForCost(float64(prevReps)*replicaCost)))
		}
		pts = append(pts, fmt.Sprintf("%.1f,%.1f", x, yForCost(float64(reps)*replicaCost)))
		prevReps = reps
	}
	return pts
}

func formatShortUSD(v float64) string {
	switch {
	case v >= 1_000_000:
		return fmt.Sprintf("$%.0fM", v/1_000_000)
	case v >= 1_000:
		return fmt.Sprintf("$%.0fk", v/1_000)
	default:
		return fmt.Sprintf("$%.0f", v)
	}
}

func niceCeil(v float64) float64 {
	if v <= 0 {
		return 1
	}
	mag := math.Pow(10, math.Floor(math.Log10(v)))
	norm := v / mag
	switch {
	case norm <= 1.0:
		return 1.0 * mag
	case norm <= 2.0:
		return 2.0 * mag
	case norm <= 5.0:
		return 5.0 * mag
	default:
		return 10.0 * mag
	}
}

func xmlEscape(s string) string {
	replacer := strings.NewReplacer(
		"&", "&amp;",
		"<", "&lt;",
		">", "&gt;",
		`"`, "&quot;",
		"'", "&apos;",
	)
	return replacer.Replace(s)
}
