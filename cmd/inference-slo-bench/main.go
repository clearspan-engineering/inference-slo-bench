package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/clearspan-engineering/inference-slo-bench/internal/demo"
	"github.com/clearspan-engineering/inference-slo-bench/internal/economics"
	"github.com/clearspan-engineering/inference-slo-bench/internal/metrics"
	"github.com/clearspan-engineering/inference-slo-bench/internal/report"
	"github.com/clearspan-engineering/inference-slo-bench/internal/runner"
	"github.com/clearspan-engineering/inference-slo-bench/internal/workload"
)

var version = "v0.1.0"

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("inference-slo-bench", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		demoMode          bool
		endpoint          string
		model             string
		profileName       string
		promptsPath       string
		concurrencySpec   string
		requestsPerLevel  int
		maxTokensOverride int
		sloTTFTMs         float64
		sloTPOTMs         float64
		sloE2EMs          float64
		apiKeyEnv         string
		timeoutSec        int
		gpuProfile        string
		compareAPI        string
		dailyRequests     int
		headroom          float64
		peakToAvg         float64
		minReplicas       int
		useSpot           bool
		gpuHourlyOverride float64
		pricingFile       string
		format            string
		outputPath        string
		svgOutPath        string
		failOnSLO         bool
		targetConcurrency int
		showVersion       bool
	)

	fs.BoolVar(&demoMode, "demo", false, "Run offline demo mode with an in-process streaming SSE mock vLLM server")
	fs.StringVar(&endpoint, "endpoint", "", "OpenAI-compatible base URL or /v1/chat/completions endpoint (HTTPS required for remote hosts)")
	fs.StringVar(&model, "model", "", "Model ID sent in chat completion requests")
	fs.StringVar(&profileName, "profile", workload.DefaultProfileName, "Built-in workload profile: short-chat, enterprise-rag, agent-tool-call, long-context")
	fs.StringVar(&promptsPath, "prompts", "", "Path to custom JSONL prompts dataset (overrides --profile)")
	fs.StringVar(&concurrencySpec, "concurrency", "", "Comma-separated concurrency sweep levels (default: 1,4,8,16; demo: 1,4,8,16,24)")
	fs.IntVar(&requestsPerLevel, "requests", 0, "Requests per concurrency level (0 = auto-size per level)")
	fs.IntVar(&maxTokensOverride, "max-tokens", 0, "Override max output tokens per request (0 = use profile default)")
	fs.Float64Var(&sloTTFTMs, "slo-ttft-ms", workload.DefaultTTFTMs, "P95 Time-to-First-Token SLO threshold in ms")
	fs.Float64Var(&sloTPOTMs, "slo-tpot-ms", workload.DefaultTPOTMs, "P95 Time-Per-Output-Token SLO threshold in ms")
	fs.Float64Var(&sloE2EMs, "slo-e2e-ms", workload.DefaultE2EMs, "P95 End-to-End latency SLO threshold in ms (0 disables E2E gate)")
	fs.StringVar(&apiKeyEnv, "api-key-env", runner.DefaultAPIKeyEnv, "Environment variable containing Bearer API key")
	fs.IntVar(&timeoutSec, "timeout-sec", 120, "Per-request HTTP timeout in seconds")
	fs.StringVar(&gpuProfile, "gpu-profile", economics.DefaultGPU, "Self-hosted GPU preset: gke-l4-1x, gke-l4-4x, gke-a100-80gb-1x, gke-h100-80gb-1x, eks-g6e-xl-l40s, eks-p5-h100")
	fs.StringVar(&compareAPI, "compare-api", economics.DefaultAPI, "Target frontier API preset: claude-sonnet, gpt-4o, gpt-4o-mini, gemini-2.5-pro, gemini-2.5-flash")
	fs.IntVar(&dailyRequests, "daily-requests", 50_000, "Target daily request volume for break-even and recommendation")
	fs.Float64Var(&headroom, "headroom", economics.DefaultHeadrm, "HA and burst capacity headroom multiplier (e.g. 1.4)")
	fs.Float64Var(&peakToAvg, "peak-to-avg", economics.DefaultPeakAvg, "Diurnal peak-to-average traffic ratio (e.g. 2.0)")
	fs.IntVar(&minReplicas, "min-replicas", economics.DefaultMinRep, "Minimum GPU replicas for HA")
	fs.BoolVar(&useSpot, "use-spot", false, "Use Spot/CUD hourly GPU pricing instead of On-Demand for active recommendation")
	fs.Float64Var(&gpuHourlyOverride, "gpu-hourly", 0, "Override active GPU hourly USD rate (0 = use preset)")
	fs.StringVar(&pricingFile, "pricing-file", "", "Optional JSON file overriding GPU/API pricing presets")
	fs.StringVar(&format, "format", "terminal", "Output format: terminal, markdown, json")
	fs.StringVar(&outputPath, "output", "", "Write rendered report to file (mode 0600)")
	fs.StringVar(&svgOutPath, "svg-out", "", "Write standalone dark-themed SVG chart to file (mode 0600)")
	fs.BoolVar(&failOnSLO, "fail-on-slo", false, "Exit with code 2 if max SLO goodput == 0 or --target-concurrency violates SLO")
	fs.IntVar(&targetConcurrency, "target-concurrency", 0, "Required concurrency level checked by --fail-on-slo (0 = require at least one passing level)")
	fs.BoolVar(&showVersion, "version", false, "Print version and exit")

	fs.Usage = func() {
		fmt.Fprintf(stderr, "inference-slo-bench (%s) — Zero-dependency LLM Streaming SLO Benchmarker & GPU Break-Even Calculator\n\n", version)
		fmt.Fprintf(stderr, "Usage:\n  inference-slo-bench --demo [--svg-out chart.svg]\n")
		fmt.Fprintf(stderr, "  inference-slo-bench --endpoint https://... --model <id> [flags]\n\nFlags:\n")
		fs.PrintDefaults()
	}

	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 1
	}

	if showVersion {
		fmt.Fprintf(stdout, "inference-slo-bench %s\n", version)
		return 0
	}

	format = strings.ToLower(strings.TrimSpace(format))
	switch format {
	case "terminal", "markdown", "json":
	default:
		fmt.Fprintf(stderr, "error: invalid --format %q (must be terminal, markdown, or json)\n", format)
		return 1
	}

	slo := workload.SLOTargets{
		TTFTMs: sloTTFTMs,
		TPOTMs: sloTPOTMs,
		E2EMs:  sloE2EMs,
	}
	if err := slo.Validate(); err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	// Load workload prompts
	var (
		prompts          []workload.PromptItem
		workloadLabel    string
		targetOutTokens  int
		err              error
	)
	if promptsPath != "" {
		defaultMax := maxTokensOverride
		if defaultMax <= 0 {
			defaultMax = 300
		}
		prompts, err = workload.LoadJSONL(promptsPath, defaultMax)
		if err != nil {
			fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		workloadLabel = "custom:" + promptsPath
		targetOutTokens = prompts[0].MaxOutputTokens
	} else {
		prof, err := workload.GetProfile(profileName)
		if err != nil {
			fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		prompts = prof.Prompts
		workloadLabel = prof.Name
		targetOutTokens = prof.DefaultMaxTokens
	}
	if maxTokensOverride > 0 {
		prompts = workload.ApplyMaxTokensOverride(prompts, maxTokensOverride)
		targetOutTokens = maxTokensOverride
	}

	// Resolve demo vs live settings
	mode := "live"
	var demoSrv *demo.Server
	if demoMode {
		mode = "demo"
		demoSrv = demo.Start()
		defer demoSrv.Close()
		endpoint = demoSrv.URL()
		if strings.TrimSpace(model) == "" {
			model = demo.DefaultDemoModel
		}
		if strings.TrimSpace(concurrencySpec) == "" {
			concurrencySpec = demo.DefaultDemoConcurrencies
		}
	} else {
		if strings.TrimSpace(endpoint) == "" {
			fmt.Fprintf(stderr, "error: --endpoint is required (or pass --demo for offline demonstration)\n")
			return 1
		}
		if strings.TrimSpace(model) == "" {
			fmt.Fprintf(stderr, "error: --model is required for live benchmarks\n")
			return 1
		}
		if strings.TrimSpace(concurrencySpec) == "" {
			concurrencySpec = "1,4,8,16"
		}
	}

	concurrencies, err := workload.ParseConcurrencies(concurrencySpec)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	if targetConcurrency > 0 {
		found := false
		for _, c := range concurrencies {
			if c == targetConcurrency {
				found = true
				break
			}
		}
		if !found {
			fmt.Fprintf(stderr, "error: --target-concurrency %d is not included in --concurrency %q\n", targetConcurrency, concurrencySpec)
			return 1
		}
	}

	// Load pricing catalog
	catalog := economics.DefaultCatalog()
	if pricingFile != "" {
		if err := catalog.LoadOverrides(pricingFile); err != nil {
			fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
	}

	// Build and run streaming benchmark
	benchRunner, err := runner.New(runner.Config{
		Endpoint:         endpoint,
		Model:            model,
		APIKeyEnv:        apiKeyEnv,
		Concurrencies:    concurrencies,
		RequestsPerLevel: requestsPerLevel,
		Timeout:          time.Duration(timeoutSec) * time.Second,
		Temperature:      0.2,
		AutoFastDemo:     demoMode && requestsPerLevel == 0,
	})
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	rawLevels, err := benchRunner.RunSweep(ctx, prompts, slo)
	if err != nil {
		fmt.Fprintf(stderr, "error: benchmark failed: %v\n", err)
		return 1
	}

	sweep := metrics.Aggregate(rawLevels, slo)

	// Translate sweep goodput & token shape into Economics input
	goodputForEcon := sweep.SustainableGoodputReqPerSec
	avgInTokens := sweep.AvgInputTokens
	avgOutTokens := sweep.AvgOutputTokens
	goodputNote := ""

	if demoMode && sweep.MaxSLOConcurrency > 0 {
		// In offline --demo mode, each SSE response streams 6 tokens to finish in ~2s;
		// project sustainable full-length goodput from the measured knee concurrency, TTFT, and TPOT.
		projected := demo.ProjectFullResponseGoodput(sweep.MaxSLOConcurrency, sweep.KneeTTFTP50Ms, sweep.KneeTPOTP50Ms, targetOutTokens)
		goodputForEcon = projected
		avgOutTokens = float64(targetOutTokens)
		goodputNote = fmt.Sprintf(
			"Offline --demo fast-streams %d real SSE tokens/req for ~2s execution; economics projects full %d-token response goodput (%.2f req/s) directly from measured knee C=%d, TTFT P50 %.1fms, and TPOT P50 %.1fms.",
			demo.DemoStreamTokens, targetOutTokens, projected, sweep.MaxSLOConcurrency, sweep.KneeTTFTP50Ms, sweep.KneeTPOTP50Ms,
		)
	}

	econ, err := economics.Analyze(catalog, economics.AnalysisInput{
		GPUProfileID:          gpuProfile,
		TargetAPIID:           compareAPI,
		SustainableGoodputRPS: goodputForEcon,
		AvgInputTokens:        avgInTokens,
		AvgOutputTokens:       avgOutTokens,
		DailyRequests:         dailyRequests,
		HeadroomFactor:        headroom,
		PeakToAvgRatio:        peakToAvg,
		MinReplicas:           minReplicas,
		UseSpotOrCUD:          useSpot,
		GPUHourlyOverride:     gpuHourlyOverride,
		GoodputNote:           goodputNote,
	})
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	endpointDisplay := benchRunner.Endpoint()
	if demoMode {
		endpointDisplay = "in-process://demo-vllm-sse (" + benchRunner.Endpoint() + ")"
	}
	rep := report.New(version, mode, endpointDisplay, model, workloadLabel, sweep, econ)

	var rendered string
	switch format {
	case "terminal":
		useColor := outputPath == "" && stdout == os.Stdout && report.ShouldUseColor()
		rendered = report.RenderTerminal(rep, useColor)
	case "markdown":
		rendered = report.RenderMarkdown(rep)
	case "json":
		rendered, err = report.RenderJSON(rep)
		if err != nil {
			fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
	}

	if outputPath != "" {
		if err := report.WriteSecureFile(outputPath, []byte(rendered)); err != nil {
			fmt.Fprintf(stderr, "error: write output file: %v\n", err)
			return 1
		}
	} else {
		fmt.Fprint(stdout, rendered)
	}

	if svgOutPath != "" {
		svg := report.RenderSVG(rep)
		if err := report.WriteSecureFile(svgOutPath, []byte(svg)); err != nil {
			fmt.Fprintf(stderr, "error: write svg file: %v\n", err)
			return 1
		}
	}

	if failOnSLO {
		if sweep.SustainableGoodputReqPerSec <= 0 || sweep.MaxSLOConcurrency == 0 {
			fmt.Fprintf(stderr, "SLO gate failed: zero SLO-compliant goodput across all tested concurrency levels\n")
			return 2
		}
		if targetConcurrency > 0 {
			lvl, ok := sweep.LevelByConcurrency(targetConcurrency)
			if !ok || !lvl.LevelSLOPass {
				fmt.Fprintf(stderr, "SLO gate failed: target concurrency C=%d violated latency SLO (%s)\n",
					targetConcurrency, strings.Join(lvl.BreachReasons, "; "))
				return 2
			}
		}
	}

	return 0
}
