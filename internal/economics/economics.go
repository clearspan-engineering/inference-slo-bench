package economics

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"sort"
	"strings"
)

const (
	HoursPerMonth  = 730.0
	DaysPerMonth   = 30.0
	SecondsPerDay  = 86400.0
	DefaultGPU     = "gke-l4-4x"
	DefaultAPI     = "claude-sonnet"
	DefaultHeadrm  = 1.4
	DefaultPeakAvg = 2.0
	DefaultMinRep  = 2
)

// StandardDailyVolumes are the reference traffic volumes evaluated on the cost curve.
var StandardDailyVolumes = []int{1_000, 10_000, 50_000, 100_000, 250_000, 500_000, 1_000_000}

// Recommendation represents the executive infrastructure verdict.
type Recommendation string

const (
	RecommendStayOnAPI       Recommendation = "STAY_ON_API"
	RecommendHybridSpillover Recommendation = "HYBRID_SPILLOVER"
	RecommendSelfHostGPU     Recommendation = "SELF_HOST_GPU"
)

// GPUProfile describes hourly pricing and hardware specs for a self-hosted GPU replica.
type GPUProfile struct {
	ID                 string  `json:"id"`
	Name               string  `json:"name"`
	Cloud              string  `json:"cloud"`
	Accelerator        string  `json:"accelerator"`
	GPUCount           int     `json:"gpuCount"`
	VRAMGB             int     `json:"vramGb"`
	OnDemandHourlyUSD  float64 `json:"onDemandHourlyUsd"`
	SpotOrCUDHourlyUSD float64 `json:"spotOrCudHourlyUsd"`
}

// MonthlyCostUSD returns monthly cost (730 hours) for one replica.
func (g GPUProfile) MonthlyCostUSD(useSpot bool) float64 {
	if useSpot {
		return round2(g.SpotOrCUDHourlyUSD * HoursPerMonth)
	}
	return round2(g.OnDemandHourlyUSD * HoursPerMonth)
}

// APIProfile describes per-1M token pricing for a frontier LLM API.
type APIProfile struct {
	ID            string  `json:"id"`
	Name          string  `json:"name"`
	Provider      string  `json:"provider"`
	InputPer1MUSD float64 `json:"inputPer1MUsd"`
	OutputPer1MUSD float64 `json:"outputPer1MUsd"`
}

// CostPerRequestUSD computes the frontier API cost for a single request.
func (a APIProfile) CostPerRequestUSD(inputTokens, outputTokens float64) float64 {
	return (inputTokens*a.InputPer1MUSD + outputTokens*a.OutputPer1MUSD) / 1_000_000.0
}

// PricingCatalog holds GPU and API pricing presets.
type PricingCatalog struct {
	GPUs map[string]GPUProfile `json:"gpus"`
	APIs map[string]APIProfile `json:"apis"`
}

// DefaultCatalog returns transparent built-in GPU and Frontier API pricing presets.
func DefaultCatalog() PricingCatalog {
	return PricingCatalog{
		GPUs: map[string]GPUProfile{
			"gke-l4-1x": {
				ID:                 "gke-l4-1x",
				Name:               "GKE g2-standard-8 (1x L4 24GB)",
				Cloud:              "GCP",
				Accelerator:        "NVIDIA L4",
				GPUCount:           1,
				VRAMGB:             24,
				OnDemandHourlyUSD:  0.85,
				SpotOrCUDHourlyUSD: 0.52,
			},
			"gke-l4-4x": {
				ID:                 "gke-l4-4x",
				Name:               "GKE g2-standard-48 (4x L4 96GB)",
				Cloud:              "GCP",
				Accelerator:        "NVIDIA L4",
				GPUCount:           4,
				VRAMGB:             96,
				OnDemandHourlyUSD:  3.45,
				SpotOrCUDHourlyUSD: 2.15,
			},
			"gke-a100-80gb-1x": {
				ID:                 "gke-a100-80gb-1x",
				Name:               "GKE a2-ultragpu-1g (1x A100 80GB)",
				Cloud:              "GCP",
				Accelerator:        "NVIDIA A100 80GB",
				GPUCount:           1,
				VRAMGB:             80,
				OnDemandHourlyUSD:  5.07,
				SpotOrCUDHourlyUSD: 3.19,
			},
			"gke-h100-80gb-1x": {
				ID:                 "gke-h100-80gb-1x",
				Name:               "GKE a3-highgpu-1g (1x H100 80GB)",
				Cloud:              "GCP",
				Accelerator:        "NVIDIA H100 80GB",
				GPUCount:           1,
				VRAMGB:             80,
				OnDemandHourlyUSD:  11.06,
				SpotOrCUDHourlyUSD: 6.97,
			},
			"eks-g6e-xl-l40s": {
				ID:                 "eks-g6e-xl-l40s",
				Name:               "EKS g6e.xlarge (1x L40S 48GB)",
				Cloud:              "AWS",
				Accelerator:        "NVIDIA L40S",
				GPUCount:           1,
				VRAMGB:             48,
				OnDemandHourlyUSD:  1.86,
				SpotOrCUDHourlyUSD: 1.12,
			},
			"eks-p5-h100": {
				ID:                 "eks-p5-h100",
				Name:               "EKS p5.48xlarge (8x H100 640GB)",
				Cloud:              "AWS",
				Accelerator:        "NVIDIA H100 80GB",
				GPUCount:           8,
				VRAMGB:             640,
				OnDemandHourlyUSD:  98.32,
				SpotOrCUDHourlyUSD: 58.99,
			},
		},
		APIs: map[string]APIProfile{
			"gemini-2.5-flash": {
				ID:             "gemini-2.5-flash",
				Name:           "Gemini 2.5 Flash",
				Provider:       "Google",
				InputPer1MUSD:  0.15,
				OutputPer1MUSD: 0.60,
			},
			"gemini-2.5-pro": {
				ID:             "gemini-2.5-pro",
				Name:           "Gemini 2.5 Pro",
				Provider:       "Google",
				InputPer1MUSD:  1.25,
				OutputPer1MUSD: 10.00,
			},
			"claude-sonnet": {
				ID:             "claude-sonnet",
				Name:           "Claude Sonnet",
				Provider:       "Anthropic",
				InputPer1MUSD:  3.00,
				OutputPer1MUSD: 15.00,
			},
			"gpt-4o": {
				ID:             "gpt-4o",
				Name:           "GPT-4o",
				Provider:       "OpenAI",
				InputPer1MUSD:  2.50,
				OutputPer1MUSD: 10.00,
			},
			"gpt-4o-mini": {
				ID:             "gpt-4o-mini",
				Name:           "GPT-4o mini",
				Provider:       "OpenAI",
				InputPer1MUSD:  0.15,
				OutputPer1MUSD: 0.60,
			},
		},
	}
}

// GPUProfileIDs returns sorted GPU preset IDs.
func (c PricingCatalog) GPUProfileIDs() []string {
	ids := make([]string, 0, len(c.GPUs))
	for k := range c.GPUs {
		ids = append(ids, k)
	}
	sort.Strings(ids)
	return ids
}

// APIProfileIDs returns sorted API preset IDs.
func (c PricingCatalog) APIProfileIDs() []string {
	ids := make([]string, 0, len(c.APIs))
	for k := range c.APIs {
		ids = append(ids, k)
	}
	sort.Strings(ids)
	return ids
}

// LoadOverrides merges custom GPU and API pricing overrides from a JSON file.
func (c *PricingCatalog) LoadOverrides(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read pricing file: %w", err)
	}
	var custom PricingCatalog
	if err := json.Unmarshal(data, &custom); err != nil {
		return fmt.Errorf("parse pricing JSON: %w", err)
	}
	for id, g := range custom.GPUs {
		if g.ID == "" {
			g.ID = id
		}
		if g.OnDemandHourlyUSD <= 0 {
			return fmt.Errorf("custom GPU %q must have positive onDemandHourlyUsd", id)
		}
		if g.SpotOrCUDHourlyUSD <= 0 {
			g.SpotOrCUDHourlyUSD = round2(g.OnDemandHourlyUSD * 0.62)
		}
		c.GPUs[id] = g
	}
	for id, a := range custom.APIs {
		if a.ID == "" {
			a.ID = id
		}
		if a.InputPer1MUSD < 0 || a.OutputPer1MUSD < 0 {
			return fmt.Errorf("custom API %q token prices must be non-negative", id)
		}
		c.APIs[id] = a
	}
	return nil
}

// AnalysisInput configures the GPU vs. Frontier API break-even model.
type AnalysisInput struct {
	GPUProfileID          string
	TargetAPIID           string
	SustainableGoodputRPS float64 // SLO-compliant req/s per single GPU replica
	AvgInputTokens        float64
	AvgOutputTokens       float64
	DailyRequests         int
	HeadroomFactor        float64 // e.g., 1.4x for HA + burst
	PeakToAvgRatio        float64 // e.g., 2.0x diurnal business-hours spike
	MinReplicas           int     // e.g., 2 for HA
	UseSpotOrCUD          bool
	GPUHourlyOverride     float64 // Optional >0 override for active GPU rate
	GoodputNote           string
}

// VolumePoint captures monthly self-hosted vs. frontier API costs at one daily request volume.
type VolumePoint struct {
	DailyRequests        int                `json:"dailyRequests"`
	MonthlyTokens        int64              `json:"monthlyTokens"`
	RequiredReplicas     int                `json:"requiredReplicas"`
	GPUOnDemandMonthly   float64            `json:"gpuOnDemandMonthlyUsd"`
	GPUSpotCUDMonthly    float64            `json:"gpuSpotCudMonthlyUsd"`
	TargetAPIMonthly     float64            `json:"targetApiMonthlyUsd"`
	APIMonthlyByID       map[string]float64 `json:"apiMonthlyByIdUsd"`
}

// APIComparison summarizes break-even thresholds against one frontier API.
type APIComparison struct {
	API                          APIProfile `json:"api"`
	CostPerRequestUSD            float64    `json:"costPerRequestUsd"`
	APIMonthlyAtTargetUSD        float64    `json:"apiMonthlyAtTargetUsd"`
	APIEffectivePer1MTokensUSD   float64    `json:"apiEffectivePer1MTokensUsd"`
	BreakEvenReachableOnDemand   bool       `json:"breakEvenReachableOnDemand"`
	BreakEvenDailyReqsOnDemand   int        `json:"breakEvenDailyReqsOnDemand"`
	BreakEvenMonthlyTokensOnDem  int64      `json:"breakEvenMonthlyTokensOnDemand"`
	BreakEvenReachableSpotCUD    bool       `json:"breakEvenReachableSpotCud"`
	BreakEvenDailyReqsSpotCUD    int        `json:"breakEvenDailyReqsSpotCud"`
	BreakEvenMonthlyTokensSpot   int64      `json:"breakEvenMonthlyTokensSpotCud"`
	ActiveBreakEvenReachable     bool       `json:"activeBreakEvenReachable"`
	ActiveBreakEvenDailyReqs     int        `json:"activeBreakEvenDailyReqs"`
	ActiveBreakEvenMonthlyTokens int64      `json:"activeBreakEvenMonthlyTokens"`
	MonthlySavingsAtTargetUSD    float64    `json:"monthlySavingsAtTargetUsd"`
	VerdictAtTarget              string     `json:"verdictAtTarget"`
}

// AnalysisReport contains the complete break-even and TCO comparison.
type AnalysisReport struct {
	GPU                         GPUProfile      `json:"gpu"`
	TargetAPI                   APIProfile      `json:"targetApi"`
	UseSpotOrCUD                bool            `json:"useSpotOrCud"`
	ActiveGPUHourlyUSD          float64         `json:"activeGpuHourlyUsd"`
	ActiveReplicaMonthlyUSD     float64         `json:"activeReplicaMonthlyUsd"`
	SustainableGoodputRPS       float64         `json:"sustainableGoodputRps"`
	CapacityPerReplicaDailyReqs int             `json:"capacityPerReplicaDailyReqs"`
	AvgInputTokens              float64         `json:"avgInputTokens"`
	AvgOutputTokens             float64         `json:"avgOutputTokens"`
	HeadroomFactor              float64         `json:"headroomFactor"`
	PeakToAvgRatio              float64         `json:"peakToAvgRatio"`
	MinReplicas                 int             `json:"minReplicas"`
	DailyRequests               int             `json:"dailyRequests"`
	MonthlyRequests             int64           `json:"monthlyRequests"`
	MonthlyTokens               int64           `json:"monthlyTokens"`
	RequiredReplicasAtTarget    int             `json:"requiredReplicasAtTarget"`
	GPUOnDemandMonthlyAtTarget  float64         `json:"gpuOnDemandMonthlyAtTargetUsd"`
	GPUSpotCUDMonthlyAtTarget   float64         `json:"gpuSpotCudMonthlyAtTargetUsd"`
	ActiveGPUMonthlyAtTarget    float64         `json:"activeGpuMonthlyAtTargetUsd"`
	TargetAPIMonthlyAtTarget    float64         `json:"targetApiMonthlyAtTargetUsd"`
	GPUEffectivePer1MTokensUSD  float64         `json:"gpuEffectivePer1MTokensUsd"`
	APIEffectivePer1MTokensUSD  float64         `json:"apiEffectivePer1MTokensUsd"`
	MonthlySavingsUSD           float64         `json:"monthlySavingsUsd"`
	AnnualSavingsUSD            float64         `json:"annualSavingsUsd"`
	Recommendation              Recommendation  `json:"recommendation"`
	RecommendationRationale     string          `json:"recommendationRationale"`
	GoodputNote                 string          `json:"goodputNote,omitempty"`
	VolumeCurve                 []VolumePoint   `json:"volumeCurve"`
	APIComparisons              []APIComparison `json:"apiComparisons"`
}

// Analyze calculates GPU replica sizing, monthly cost curves, break-even volumes, and recommendation.
func Analyze(catalog PricingCatalog, in AnalysisInput) (AnalysisReport, error) {
	if in.GPUProfileID == "" {
		in.GPUProfileID = DefaultGPU
	}
	if in.TargetAPIID == "" {
		in.TargetAPIID = DefaultAPI
	}
	gpu, ok := catalog.GPUs[in.GPUProfileID]
	if !ok {
		return AnalysisReport{}, fmt.Errorf("unknown gpu-profile %q (available: %s)", in.GPUProfileID, strings.Join(catalog.GPUProfileIDs(), ", "))
	}
	targetAPI, ok := catalog.APIs[in.TargetAPIID]
	if !ok {
		return AnalysisReport{}, fmt.Errorf("unknown compare-api %q (available: %s)", in.TargetAPIID, strings.Join(catalog.APIProfileIDs(), ", "))
	}
	if in.GPUHourlyOverride > 0 {
		if in.UseSpotOrCUD {
			gpu.SpotOrCUDHourlyUSD = in.GPUHourlyOverride
		} else {
			gpu.OnDemandHourlyUSD = in.GPUHourlyOverride
		}
	}
	if in.HeadroomFactor <= 0 {
		in.HeadroomFactor = DefaultHeadrm
	}
	if in.PeakToAvgRatio <= 0 {
		in.PeakToAvgRatio = DefaultPeakAvg
	}
	if in.MinReplicas <= 0 {
		in.MinReplicas = DefaultMinRep
	}
	if in.DailyRequests <= 0 {
		return AnalysisReport{}, errors.New("daily-requests must be positive")
	}

	activeHourly := gpu.OnDemandHourlyUSD
	if in.UseSpotOrCUD {
		activeHourly = gpu.SpotOrCUDHourlyUSD
	}
	onDemandReplicaMo := gpu.MonthlyCostUSD(false)
	spotReplicaMo := gpu.MonthlyCostUSD(true)
	activeReplicaMo := round2(activeHourly * HoursPerMonth)

	totalTokensPerReq := in.AvgInputTokens + in.AvgOutputTokens
	if totalTokensPerReq <= 0 {
		totalTokensPerReq = 1
	}

	capPerReplicaDaily := 0.0
	if in.SustainableGoodputRPS > 0 {
		capPerReplicaDaily = (in.SustainableGoodputRPS * SecondsPerDay) / (in.PeakToAvgRatio * in.HeadroomFactor)
	}

	replicasFor := func(dailyReqs int) int {
		if capPerReplicaDaily <= 0 {
			return 0
		}
		needed := int(math.Ceil(float64(dailyReqs) / capPerReplicaDaily))
		if needed < in.MinReplicas {
			needed = in.MinReplicas
		}
		return needed
	}

	reqReplicasTarget := replicasFor(in.DailyRequests)
	gpuOnDemandTarget := round2(float64(reqReplicasTarget) * onDemandReplicaMo)
	gpuSpotTarget := round2(float64(reqReplicasTarget) * spotReplicaMo)
	activeGPUTarget := round2(float64(reqReplicasTarget) * activeReplicaMo)

	monthlyReqs := int64(in.DailyRequests) * int64(DaysPerMonth)
	monthlyTokens := int64(math.Round(float64(monthlyReqs) * totalTokensPerReq))

	targetAPICostPerReq := targetAPI.CostPerRequestUSD(in.AvgInputTokens, in.AvgOutputTokens)
	targetAPIMonthly := round2(float64(monthlyReqs) * targetAPICostPerReq)

	gpuEffPer1M := 0.0
	apiEffPer1M := 0.0
	if monthlyTokens > 0 {
		gpuEffPer1M = round2(activeGPUTarget / (float64(monthlyTokens) / 1_000_000.0))
		apiEffPer1M = round2(targetAPIMonthly / (float64(monthlyTokens) / 1_000_000.0))
	}

	// Build monthly cost curve across standard daily volumes.
	apiIDs := catalog.APIProfileIDs()
	curve := make([]VolumePoint, 0, len(StandardDailyVolumes))
	for _, daily := range StandardDailyVolumes {
		reps := replicasFor(daily)
		moReqs := float64(daily) * DaysPerMonth
		moTok := int64(math.Round(moReqs * totalTokensPerReq))
		apiCosts := make(map[string]float64, len(apiIDs))
		for _, id := range apiIDs {
			api := catalog.APIs[id]
			apiCosts[id] = round2(moReqs * api.CostPerRequestUSD(in.AvgInputTokens, in.AvgOutputTokens))
		}
		curve = append(curve, VolumePoint{
			DailyRequests:      daily,
			MonthlyTokens:      moTok,
			RequiredReplicas:   reps,
			GPUOnDemandMonthly: round2(float64(reps) * onDemandReplicaMo),
			GPUSpotCUDMonthly:  round2(float64(reps) * spotReplicaMo),
			TargetAPIMonthly:   apiCosts[targetAPI.ID],
			APIMonthlyByID:     apiCosts,
		})
	}

	// Build break-even comparison across all frontier APIs.
	comparisons := make([]APIComparison, 0, len(apiIDs))
	var targetComparison APIComparison
	for _, id := range apiIDs {
		api := catalog.APIs[id]
		cpr := api.CostPerRequestUSD(in.AvgInputTokens, in.AvgOutputTokens)
		apiMoTarget := round2(float64(monthlyReqs) * cpr)
		apiEff := 0.0
		if monthlyTokens > 0 {
			apiEff = round2(apiMoTarget / (float64(monthlyTokens) / 1_000_000.0))
		}

		beOnDemOK, beOnDemDaily := solveBreakEvenDaily(capPerReplicaDaily, in.MinReplicas, onDemandReplicaMo, cpr)
		beSpotOK, beSpotDaily := solveBreakEvenDaily(capPerReplicaDaily, in.MinReplicas, spotReplicaMo, cpr)

		activeOK, activeDaily := beOnDemOK, beOnDemDaily
		if in.UseSpotOrCUD {
			activeOK, activeDaily = beSpotOK, beSpotDaily
		}

		savings := round2(apiMoTarget - activeGPUTarget)
		verdict := verdictString(in.SustainableGoodputRPS, activeOK, activeGPUTarget, apiMoTarget)

		comp := APIComparison{
			API:                          api,
			CostPerRequestUSD:            round6(cpr),
			APIMonthlyAtTargetUSD:        apiMoTarget,
			APIEffectivePer1MTokensUSD:   apiEff,
			BreakEvenReachableOnDemand:   beOnDemOK,
			BreakEvenDailyReqsOnDemand:   beOnDemDaily,
			BreakEvenMonthlyTokensOnDem:  int64(math.Round(float64(beOnDemDaily) * DaysPerMonth * totalTokensPerReq)),
			BreakEvenReachableSpotCUD:    beSpotOK,
			BreakEvenDailyReqsSpotCUD:    beSpotDaily,
			BreakEvenMonthlyTokensSpot:   int64(math.Round(float64(beSpotDaily) * DaysPerMonth * totalTokensPerReq)),
			ActiveBreakEvenReachable:     activeOK,
			ActiveBreakEvenDailyReqs:     activeDaily,
			ActiveBreakEvenMonthlyTokens: int64(math.Round(float64(activeDaily) * DaysPerMonth * totalTokensPerReq)),
			MonthlySavingsAtTargetUSD:    savings,
			VerdictAtTarget:              verdict,
		}
		comparisons = append(comparisons, comp)
		if id == targetAPI.ID {
			targetComparison = comp
		}
	}

	// Sort comparisons: target API first, then highest API monthly cost descending.
	sort.Slice(comparisons, func(i, j int) bool {
		if comparisons[i].API.ID == targetAPI.ID {
			return true
		}
		if comparisons[j].API.ID == targetAPI.ID {
			return false
		}
		return comparisons[i].APIMonthlyAtTargetUSD > comparisons[j].APIMonthlyAtTargetUSD
	})

	rec, rationale := decideRecommendation(in, gpu, targetAPI, reqReplicasTarget, activeGPUTarget, targetAPIMonthly, targetComparison)

	monthlySavings := round2(targetAPIMonthly - activeGPUTarget)
	if in.SustainableGoodputRPS <= 0 {
		monthlySavings = 0
	}

	return AnalysisReport{
		GPU:                         gpu,
		TargetAPI:                   targetAPI,
		UseSpotOrCUD:                in.UseSpotOrCUD,
		ActiveGPUHourlyUSD:          round2(activeHourly),
		ActiveReplicaMonthlyUSD:     activeReplicaMo,
		SustainableGoodputRPS:       round2(in.SustainableGoodputRPS),
		CapacityPerReplicaDailyReqs: int(math.Floor(capPerReplicaDaily)),
		AvgInputTokens:              round2(in.AvgInputTokens),
		AvgOutputTokens:             round2(in.AvgOutputTokens),
		HeadroomFactor:              in.HeadroomFactor,
		PeakToAvgRatio:              in.PeakToAvgRatio,
		MinReplicas:                 in.MinReplicas,
		DailyRequests:               in.DailyRequests,
		MonthlyRequests:             monthlyReqs,
		MonthlyTokens:               monthlyTokens,
		RequiredReplicasAtTarget:    reqReplicasTarget,
		GPUOnDemandMonthlyAtTarget:  gpuOnDemandTarget,
		GPUSpotCUDMonthlyAtTarget:   gpuSpotTarget,
		ActiveGPUMonthlyAtTarget:    activeGPUTarget,
		TargetAPIMonthlyAtTarget:    targetAPIMonthly,
		GPUEffectivePer1MTokensUSD:  gpuEffPer1M,
		APIEffectivePer1MTokensUSD:  apiEffPer1M,
		MonthlySavingsUSD:           monthlySavings,
		AnnualSavingsUSD:            round2(monthlySavings * 12.0),
		Recommendation:              rec,
		RecommendationRationale:     rationale,
		GoodputNote:                 in.GoodputNote,
		VolumeCurve:                 curve,
		APIComparisons:              comparisons,
	}, nil
}

// solveBreakEvenDaily finds the smallest daily request volume where self-hosted GPU cost <= frontier API cost.
// Returns (false, 0) if the GPU unit cost at 100% SLO-compliant capacity still exceeds the API unit cost.
func solveBreakEvenDaily(capPerReplicaDaily float64, minReplicas int, replicaMonthlyUSD, apiCostPerReqUSD float64) (bool, int) {
	if capPerReplicaDaily <= 0 || replicaMonthlyUSD <= 0 || apiCostPerReqUSD <= 0 {
		return false, 0
	}
	// Maximum API monthly revenue per single fully-loaded replica.
	apiMonthlyAtOneFullReplica := capPerReplicaDaily * DaysPerMonth * apiCostPerReqUSD
	if apiMonthlyAtOneFullReplica < replicaMonthlyUSD {
		// Even at full SLO-compliant utilization, the GPU replica costs more than the API.
		return false, 0
	}
	minMonthlyGPU := float64(minReplicas) * replicaMonthlyUSD
	dailyNeeded := int(math.Ceil(minMonthlyGPU / (DaysPerMonth * apiCostPerReqUSD)))
	if dailyNeeded < 1 {
		dailyNeeded = 1
	}
	return true, dailyNeeded
}

func verdictString(goodput float64, reachable bool, gpuMonthly, apiMonthly float64) string {
	if goodput <= 0 || !reachable {
		return string(RecommendStayOnAPI)
	}
	if apiMonthly <= 0 {
		return string(RecommendStayOnAPI)
	}
	ratio := gpuMonthly / apiMonthly
	switch {
	case ratio <= 0.85:
		return string(RecommendSelfHostGPU)
	case ratio <= 1.15:
		return string(RecommendHybridSpillover)
	default:
		return string(RecommendStayOnAPI)
	}
}

func decideRecommendation(
	in AnalysisInput,
	gpu GPUProfile,
	api APIProfile,
	replicas int,
	gpuMonthly float64,
	apiMonthly float64,
	comp APIComparison,
) (Recommendation, string) {
	if in.SustainableGoodputRPS <= 0 {
		return RecommendStayOnAPI, fmt.Sprintf(
			"Zero SLO-compliant goodput measured on %s under current latency budgets; stay on %s until model/GPU tuning restores SLO attainment.",
			gpu.ID, api.Name,
		)
	}
	if !comp.ActiveBreakEvenReachable {
		return RecommendStayOnAPI, fmt.Sprintf(
			"At %.2f req/s SLO goodput per replica, %s ($%.2f/mo/replica) never undercuts %s ($%.2f/$%.2f per 1M in/out tokens) even at full capacity.",
			in.SustainableGoodputRPS, gpu.ID, gpu.MonthlyCostUSD(in.UseSpotOrCUD), api.Name, api.InputPer1MUSD, api.OutputPer1MUSD,
		)
	}
	ratio := gpuMonthly / apiMonthly
	switch {
	case ratio <= 0.85:
		return RecommendSelfHostGPU, fmt.Sprintf(
			"At %d req/day (%d replicas of %s), self-hosting saves $%.0f/mo ($%.0f/yr, %.0f%% lower TCO) vs. %s; break-even occurs at %d req/day.",
			in.DailyRequests, replicas, gpu.ID, apiMonthly-gpuMonthly, (apiMonthly-gpuMonthly)*12, (1-ratio)*100, api.Name, comp.ActiveBreakEvenDailyReqs,
		)
	case ratio <= 1.15:
		return RecommendHybridSpillover, fmt.Sprintf(
			"At %d req/day, self-hosted %s ($%.0f/mo) is within 15%% of %s ($%.0f/mo) due to %.1fx diurnal peak provisioning; run baseline load on CUD GPUs and spill peaks to %s.",
			in.DailyRequests, gpu.ID, gpuMonthly, api.Name, apiMonthly, in.PeakToAvgRatio, api.Name,
		)
	default:
		return RecommendStayOnAPI, fmt.Sprintf(
			"At %d req/day, %s ($%.0f/mo) beats %d HA replicas of %s ($%.0f/mo); wait until volume reaches ~%d req/day before self-hosting.",
			in.DailyRequests, api.Name, apiMonthly, replicas, gpu.ID, gpuMonthly, comp.ActiveBreakEvenDailyReqs,
		)
	}
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}

func round6(v float64) float64 {
	return math.Round(v*1_000_000) / 1_000_000
}
