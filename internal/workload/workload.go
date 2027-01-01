package workload

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"
)

const (
	// MaxPromptsFileBytes caps custom JSONL prompt file reads at 50 MiB.
	MaxPromptsFileBytes = 50 * 1024 * 1024

	DefaultProfileName = "enterprise-rag"
	DefaultTTFTMs      = 500.0
	DefaultTPOTMs      = 40.0
	DefaultE2EMs       = 8000.0
)

// PromptItem represents a single prompt sent to an OpenAI-compatible chat endpoint.
type PromptItem struct {
	ID              string `json:"id"`
	System          string `json:"system,omitempty"`
	User            string `json:"user"`
	EstInputTokens  int    `json:"estInputTokens"`
	MaxOutputTokens int    `json:"maxOutputTokens"`
}

// Profile describes a built-in enterprise workload profile.
type Profile struct {
	Name              string       `json:"name"`
	Description       string       `json:"description"`
	TargetInputTokens int          `json:"targetInputTokens"`
	DefaultMaxTokens  int          `json:"defaultMaxTokens"`
	Prompts           []PromptItem `json:"prompts"`
}

// SLOTargets holds streaming latency SLO thresholds in milliseconds.
type SLOTargets struct {
	TTFTMs float64 `json:"ttftMs"`
	TPOTMs float64 `json:"tpotMs"`
	E2EMs  float64 `json:"e2eMs"`
}

// DefaultSLO returns standard interactive enterprise LLM SLO targets.
func DefaultSLO() SLOTargets {
	return SLOTargets{
		TTFTMs: DefaultTTFTMs,
		TPOTMs: DefaultTPOTMs,
		E2EMs:  DefaultE2EMs,
	}
}

// Validate checks that SLO targets are valid positive bounds.
func (s SLOTargets) Validate() error {
	if s.TTFTMs <= 0 {
		return fmt.Errorf("slo-ttft-ms must be positive, got %.2f", s.TTFTMs)
	}
	if s.TPOTMs <= 0 {
		return fmt.Errorf("slo-tpot-ms must be positive, got %.2f", s.TPOTMs)
	}
	if s.E2EMs < 0 {
		return fmt.Errorf("slo-e2e-ms must be non-negative, got %.2f", s.E2EMs)
	}
	return nil
}

// EstimateTokens approximates BPE token count using the ~4 chars/token heuristic.
func EstimateTokens(text string) int {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return 0
	}
	return (len(trimmed) + 3) / 4
}

// ParseConcurrencies parses a comma-separated list like "1,4,8,16" into sorted unique positive levels.
func ParseConcurrencies(spec string) ([]int, error) {
	if strings.TrimSpace(spec) == "" {
		return nil, errors.New("concurrency list cannot be empty")
	}
	parts := strings.Split(spec, ",")
	seen := make(map[int]struct{}, len(parts))
	levels := make([]int, 0, len(parts))
	for _, raw := range parts {
		token := strings.TrimSpace(raw)
		if token == "" {
			continue
		}
		v, err := strconv.Atoi(token)
		if err != nil || v <= 0 {
			return nil, fmt.Errorf("invalid concurrency level %q: must be a positive integer", token)
		}
		if v > 1024 {
			return nil, fmt.Errorf("concurrency level %d exceeds maximum supported limit (1024)", v)
		}
		if _, ok := seen[v]; !ok {
			seen[v] = struct{}{}
			levels = append(levels, v)
		}
	}
	if len(levels) == 0 {
		return nil, errors.New("concurrency list contained no valid values")
	}
	sort.Ints(levels)
	return levels, nil
}

// BuiltinProfileNames returns sorted names of all built-in workload profiles.
func BuiltinProfileNames() []string {
	return []string{"short-chat", "enterprise-rag", "agent-tool-call", "long-context"}
}

// GetProfile returns a built-in workload profile by name.
func GetProfile(name string) (Profile, error) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "short-chat":
		return buildShortChatProfile(), nil
	case "enterprise-rag":
		return buildEnterpriseRAGProfile(), nil
	case "agent-tool-call":
		return buildAgentToolCallProfile(), nil
	case "long-context":
		return buildLongContextProfile(), nil
	default:
		return Profile{}, fmt.Errorf("unknown workload profile %q (available: %s)", name, strings.Join(BuiltinProfileNames(), ", "))
	}
}

// ApplyMaxTokensOverride overrides MaxOutputTokens on all prompts if override > 0.
func ApplyMaxTokensOverride(prompts []PromptItem, override int) []PromptItem {
	out := make([]PromptItem, len(prompts))
	copy(out, prompts)
	if override > 0 {
		for i := range out {
			out[i].MaxOutputTokens = override
		}
	}
	return out
}

type jsonlMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type jsonlPromptRecord struct {
	ID        string         `json:"id"`
	System    string         `json:"system"`
	Prompt    string         `json:"prompt"`
	User      string         `json:"user"`
	Messages  []jsonlMessage `json:"messages"`
	MaxTokens int            `json:"max_tokens"`
}

// LoadJSONL loads custom benchmark prompts from a JSONL file.
func LoadJSONL(path string, defaultMaxTokens int) ([]PromptItem, error) {
	if defaultMaxTokens <= 0 {
		defaultMaxTokens = 256
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open prompts file: %w", err)
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("stat prompts file: %w", err)
	}
	if info.Size() > MaxPromptsFileBytes {
		return nil, fmt.Errorf("prompts file exceeds %d byte limit", MaxPromptsFileBytes)
	}

	return ParseJSONL(io.LimitReader(f, MaxPromptsFileBytes+1), defaultMaxTokens)
}

// ParseJSONL parses JSONL prompt records from an io.Reader.
func ParseJSONL(r io.Reader, defaultMaxTokens int) ([]PromptItem, error) {
	if defaultMaxTokens <= 0 {
		defaultMaxTokens = 256
	}
	scanner := bufio.NewScanner(r)
	// Support long-context lines up to 2 MiB each.
	scanner.Buffer(make([]byte, 64*1024), 2*1024*1024)

	var items []PromptItem
	lineNum := 0
	for scanner.Scan() {
		lineNum++
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var rec jsonlPromptRecord
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			return nil, fmt.Errorf("prompts line %d: invalid JSON: %w", lineNum, err)
		}

		sys := strings.TrimSpace(rec.System)
		usr := strings.TrimSpace(rec.Prompt)
		if usr == "" {
			usr = strings.TrimSpace(rec.User)
		}
		if len(rec.Messages) > 0 {
			var userParts []string
			var sysParts []string
			for _, m := range rec.Messages {
				role := strings.ToLower(strings.TrimSpace(m.Role))
				content := strings.TrimSpace(m.Content)
				if content == "" {
					continue
				}
				switch role {
				case "system":
					sysParts = append(sysParts, content)
				case "user":
					userParts = append(userParts, content)
				}
			}
			if sys == "" && len(sysParts) > 0 {
				sys = strings.Join(sysParts, "\n")
			}
			if usr == "" && len(userParts) > 0 {
				usr = strings.Join(userParts, "\n")
			}
		}

		if usr == "" {
			return nil, fmt.Errorf("prompts line %d: missing prompt/user content", lineNum)
		}

		id := strings.TrimSpace(rec.ID)
		if id == "" {
			id = fmt.Sprintf("custom-%03d", len(items)+1)
		}
		maxTok := rec.MaxTokens
		if maxTok <= 0 {
			maxTok = defaultMaxTokens
		}

		items = append(items, PromptItem{
			ID:              id,
			System:          sys,
			User:            usr,
			EstInputTokens:  EstimateTokens(sys) + EstimateTokens(usr),
			MaxOutputTokens: maxTok,
		})
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read prompts JSONL: %w", err)
	}
	if len(items) == 0 {
		return nil, errors.New("prompts file contained no prompt records")
	}
	return items, nil
}

func makePrompt(id, system, user string, maxTokens int) PromptItem {
	return PromptItem{
		ID:              id,
		System:          system,
		User:            user,
		EstInputTokens:  EstimateTokens(system) + EstimateTokens(user),
		MaxOutputTokens: maxTokens,
	}
}

func padToTargetTokens(base string, sections []string, targetTokens int) string {
	var b strings.Builder
	b.WriteString(base)
	idx := 0
	for EstimateTokens(b.String()) < targetTokens {
		b.WriteString("\n\n")
		b.WriteString(fmt.Sprintf("[doc:corpus-%02d] ", idx+1))
		b.WriteString(sections[idx%len(sections)])
		idx++
	}
	return b.String()
}

func buildShortChatProfile() Profile {
	sys := "You are a principal SRE and cloud infrastructure advisor. Provide crisp, production-tested engineering recommendations with concrete commands and failure modes."
	prompts := []PromptItem{
		makePrompt(
			"short-chat-01",
			sys,
			"Our Kubernetes deployment on GKE Standard is experiencing intermittent 502 Bad Gateway errors during rolling updates behind an external HTTPS Load Balancer. Readiness probes succeed locally, but pods receive traffic for 3-5 seconds after SIGTERM begins. Provide the exact preStop hook, terminationGracePeriodSeconds, and Container-Native Load Balancing (NEG) settings required for zero-downtime rollouts, plus how to verify endpoint draining with kubectl.",
			180,
		),
		makePrompt(
			"short-chat-02",
			sys,
			"We need to tune PostgreSQL 16 connection pooling for a Go microservice running 24 replicas on Cloud Run connecting to Cloud SQL. Each instance opens up to 15 idle connections, exhausting max_connections during traffic bursts. Recommend concrete database/sql SetMaxOpenConns, SetMaxIdleConns, SetConnMaxLifetime values and explain whether PgBouncer transaction pooling is required at this scale.",
			180,
		),
		makePrompt(
			"short-chat-03",
			sys,
			"Compare horizontal pod autoscaling on custom Prometheus queue-depth metrics versus CPU utilization for a vLLM inference deployment serving streaming chat completions on NVIDIA L4 GPUs. Explain why CPU utilization is a lagging signal for GPU-bound continuous batching and propose two specific vLLM Prometheus metrics to drive KEDA or GKE HPA scaling decisions.",
			180,
		),
		makePrompt(
			"short-chat-04",
			sys,
			"Our security review flagged an internal Go API client that follows HTTP 3xx redirects when calling user-configured webhook endpoints. Outline the exact SSRF risks of automatic redirect following, how to disable redirects cleanly in Go's net/http Client, and how to validate that remote targets enforce HTTPS while still permitting localhost during local integration tests.",
			180,
		),
	}
	// Pad lightly to stay right around ~250 input tokens per prompt.
	extra := []string{
		"Context constraints: Target cluster runs Kubernetes 1.31 with Workload Identity Federation enabled, strict NetworkPolicies blocking egress to link-local metadata endpoints, Prometheus Operator scraping /metrics every 15 seconds, and P99 latency SLO of 400ms across two availability zones.",
	}
	for i := range prompts {
		prompts[i].User = padToTargetTokens(prompts[i].User, extra, 220)
		prompts[i].EstInputTokens = EstimateTokens(prompts[i].System) + EstimateTokens(prompts[i].User)
	}

	return Profile{
		Name:              "short-chat",
		Description:       "Interactive enterprise engineering copilot (~250 input / 180 output tokens)",
		TargetInputTokens: 250,
		DefaultMaxTokens:  180,
		Prompts:           prompts,
	}
}

func buildEnterpriseRAGProfile() Profile {
	sys := "You are an enterprise architecture retrieval assistant. Answer strictly using the retrieved policy, telemetry, and RFC excerpts below. Cite every claim with its [doc:ID] tag and explicitly flag any missing evidence."
	ragCorpus := []string{
		"GKE Inference Gateway extends Kubernetes Gateway API with inference-aware routing extensions (InferencePool and InferenceModel). Rather than distributing streaming LLM traffic with naive round-robin or least-connections heuristics, the endpoint picker inspects real-time vLLM metrics including waiting request queue depth, KV-cache utilization percentage, and LoRA adapter locality. In production benchmarks across 4x NVIDIA L4 and 1x H100 nodes, KV-cache-aware routing lowers P95 Time to First Token by 32-48% at the knee of the concurrency curve while avoiding hot-spotting when long-context prompts arrive.",
		"Continuous batching schedulers execute two distinct GPU phases: compute-bound prefill (processing all input prompt tokens in parallel to populate the KV cache) and memory-bandwidth-bound decode (emitting one output token per forward pass while reading cached KV tensors from HBM). As active concurrent sequences increase, prefill requests queue behind running batches, causing TTFT to exhibit an abrupt nonlinear knee once GPU compute saturation or KV block capacity exceeds 85%. Meanwhile, decode TPOT climbs smoothly as HBM bandwidth is shared across larger active batch sizes.",
		"Enterprise FinOps governance requires evaluating self-hosted inference against frontier APIs on an apples-to-apples SLO basis. Raw peak tokens/sec measured without latency constraints overstates usable GPU capacity by 2x-3x because tail requests breach interactive UX budgets (TTFT > 500ms or TPOT > 40ms). Capacity planning must anchor on SLO-compliant Goodput (req/s per replica), multiply expected average traffic by a diurnal peak-to-average ratio (typically 2.0x-2.5x for B2B SaaS business hours), and add a 1.4x high-availability and rolling-upgrade headroom buffer with at least N+1 replicas.",
		"Security Baseline SEC-412 mandates that all production LLM inference gateways enforce TLS 1.3 for external traffic, authenticate callers via Workload Identity or short-lived OIDC tokens, restrict plaintext HTTP solely to loopback interfaces during local development, disable outbound HTTP redirects on proxy clients to block SSRF pivots to cloud metadata services, and enforce strict per-tenant token rate limits with response payload caps to prevent memory exhaustion.",
		"Multi-region GPU resilience design notes: Accelerator quota for L4, A100, and H100 nodes experiences periodic zonal stockouts. Committed Use Discounts (1-year or 3-year CUD on Google Cloud; 1-year Compute Savings Plans on AWS) reduce steady-state hourly GPU cost by 35-42% and unlock reservation assurance. Organizations experiencing steep diurnal bursts frequently adopt a Hybrid Spillover topology: steady baseline demand runs on CUD-backed GKE/EKS GPU pools while burst traffic above 80% KV-cache utilization spills seamlessly to a frontier API such as Gemini 2.5 Pro, Claude Sonnet, or GPT-4o.",
		"Observability Standard OBS-208 specifies collecting four golden streaming metrics per inference deployment: TTFT P50/P95/P99 (ms), TPOT P50/P95/P99 (ms), Inter-Token Latency jitter (ITL P95 ms), and SLO Goodput (compliant requests/sec and output tokens/sec). Alerts should page on sustained SLO attainment falling below 95% over 5-minute burn windows rather than transient single-request spikes, and every model or serving-engine upgrade must pass an automated concurrency sweep CI gate before production promotion.",
	}

	questions := []struct {
		id       string
		question string
	}{
		{"rag-01", "Synthesize an executive recommendation explaining how GKE Inference Gateway routing, KV-cache saturation dynamics, and CUD/hybrid spillover economics interact when sizing a self-hosted LLM cluster."},
		{"rag-02", "Detail the exact distinction between compute-bound prefill and memory-bandwidth-bound decode, and explain why capacity planning must use SLO-constrained goodput rather than peak raw throughput."},
		{"rag-03", "Outline the required security controls from SEC-412 and observability golden signals from OBS-208 for promoting a self-hosted vLLM service into production."},
		{"rag-04", "Design a FinOps decision framework comparing On-Demand GPUs, 1-year CUD GPUs, and Frontier APIs under a 2.0x diurnal peak-to-average workload with 1.4x HA headroom."},
	}

	prompts := make([]PromptItem, 0, len(questions))
	for i, q := range questions {
		rotated := append(append([]string{}, ragCorpus[i:]...), ragCorpus[:i]...)
		body := padToTargetTokens("Retrieved Enterprise Knowledge Base Excerpts:", rotated, 2340)
		body += "\n\nQuestion: " + q.question
		prompts = append(prompts, makePrompt(q.id, sys, body, 350))
	}

	return Profile{
		Name:              "enterprise-rag",
		Description:       "Grounded enterprise RAG synthesis (~2,400 input / 350 output tokens)",
		TargetInputTokens: 2400,
		DefaultMaxTokens:  350,
		Prompts:           prompts,
	}
}

func buildAgentToolCallProfile() Profile {
	sys := `You are an autonomous SRE triage agent operating under Level-2 supervised autonomy. You may invoke read-only observability tools to diagnose incidents, and must never execute mutating production actions without explicit human approval. Respond with a concise tool plan and structured JSON arguments.

Available Tools:
1. query_prometheus(expr: string, start: string, end: string, step: string) -> TimeSeries[]
2. search_cloud_logging(filter: string, limit: int, order: "desc"|"asc") -> LogEntry[]
3. describe_k8s_workload(cluster: string, namespace: string, kind: string, name: string) -> WorkloadStatus
4. get_vllm_metrics(pool: string, window_minutes: int) -> {kv_cache_pct, waiting_queue, ttft_p95_ms, tpot_p95_ms}
5. draft_incident_update(incident_id: string, severity: string, summary: string, next_steps: string[]) -> DraftReport`

	agentSnippets := []string{
		`Alert Payload: {"alertname":"InferenceSLOBurnFast","severity":"page","cluster":"gke-prod-us-east1","namespace":"ai-serving","service":"vllm-llama3-70b","ttft_p95_ms":842.6,"tpot_p95_ms":51.4,"slo_attainment_pct":68.2,"waiting_requests":19,"kv_cache_utilization":0.94,"active_replicas":4,"started_at":"2026-04-12T15:12:00Z"}`,
		`Recent Deployment History: Rev 48 deployed 22 minutes ago updated system prompt template (+1,100 tokens average prefix length) and bumped vLLM from v0.6.4 to v0.7.1 with --enable-prefix-caching inadvertently omitted from Helm values.yaml.`,
		`Cluster Node Telemetry: Pool gke-l4-4x-prod shows 4/4 nodes Ready, GPU utilization 98.4%, HBM used 91.2/96.0 GiB per node, zero OOMKills, Cloud Monitoring reports 2.3x traffic surge from customer batch ingestion pipeline.`,
		`Runbook Excerpt RB-19: When kv_cache_utilization > 0.90 and waiting_requests > 10, verify prefix caching flag, inspect recent prompt token length distribution P95, check HPA maxReplicas ceiling, and evaluate temporary spillover routing to frontier API backup route.`,
	}

	tasks := []struct {
		id   string
		task string
	}{
		{"agent-01", "Select the minimal ordered sequence of read-only tool calls to confirm whether the omitted prefix caching flag or traffic burst caused the TTFT spike, and produce a structured JSON action plan."},
		{"agent-02", "Correlate the recent Helm revision diff with KV-cache utilization metrics and draft a concise stakeholder incident update using draft_incident_update without triggering any mutating cluster action."},
		{"agent-03", "Determine whether horizontal scaling or spillover routing will restore P95 TTFT < 500ms faster given a 4-minute GPU node cold-start time, and emit tool calls to verify current HPA limits."},
		{"agent-04", "Audit the alert payload against RB-19, identify the single highest-leverage remediation to propose to the on-call engineer, and output the exact PromQL query to validate recovery."},
	}

	prompts := make([]PromptItem, 0, len(tasks))
	for i, t := range tasks {
		rotated := append(append([]string{}, agentSnippets[i:]...), agentSnippets[:i]...)
		body := padToTargetTokens("Incident Context & Telemetry Snapshot:", rotated, 1020)
		body += "\n\nDirective: " + t.task
		prompts = append(prompts, makePrompt(t.id, sys, body, 140))
	}

	return Profile{
		Name:              "agent-tool-call",
		Description:       "Multi-tool SRE agent reasoning & JSON tool selection (~1,200 input / 140 output tokens)",
		TargetInputTokens: 1200,
		DefaultMaxTokens:  140,
		Prompts:           prompts,
	}
}

func buildLongContextProfile() Profile {
	sys := "You are a principal distributed systems reviewer auditing a full multi-service architecture RFC, Terraform diff, and postmortem corpus. Synthesize cross-cutting risks, latency bottlenecks, and concrete action items with citations."
	longSections := []string{
		"Postmortem PM-2026-014 (Inference Gateway Saturation): During Q1 enterprise onboarding, a customer enabled automated document summarization across 14,000 PDF contracts simultaneously. Average input prompt length jumped from 1,800 tokens to 7,900 tokens. Because prefill FLOPs scale super-linearly with sequence length and KV cache memory scales linearly with token count, active batch concurrency collapsed from 16 to 5 before preemptions triggered. Requests queued for 1.8s-4.2s prior to first token emission, causing client SDK retries that amplified load by 2.6x. Remediation required per-tenant token-bucket rate limiting, chunked prefill activation (--enable-chunked-prefill), and automatic spillover of >6k-token batch jobs to an asynchronous queue.",
		"Terraform Plan Excerpt (modules/gke-gpu-pool/main.tf): Provisioning google_container_node_pool.a3_inference with machine_type a3-highgpu-1g (1x H100 80GB), spot=false for baseline pool (min_count=2, max_count=6) and spot=true for elastic burst pool (min_count=0, max_count=8). Node taints apply nvidia.com/gpu=present:NoSchedule. Shielded GKE nodes enforce secure boot and integrity monitoring. Private nodes communicate with Artifact Registry and Secret Manager strictly over Private Google Access with zero external IP addresses.",
		"Capacity & FinOps Modeling Appendix: On-demand H100 80GB pricing at $11.06/hr equates to $8,073.80/month per replica (730 hrs/mo), whereas 1-year Committed Use Discount pricing drops to $6.97/hr ($5,088.10/month). For workloads averaging 8,000 input tokens and 400 output tokens per request, a frontier API priced at $3.00/1M input and $15.00/1M output costs $0.030 per request ($9,000/month at 10,000 req/day; $45,000/month at 50,000 req/day). Consequently, long-context high-volume pipelines reach self-hosted GPU break-even dramatically earlier than short-chat workloads—provided KV-cache memory fits within HBM without triggering swap preemptions.",
		"vLLM Serving Benchmark Notes: Comparing FP16 vs FP8 KV-cache quantization on 8k-token prompts demonstrated a 1.85x increase in maximum SLO-compliant concurrency (from C=4 to C=8 on 80GB HBM) with <0.3% degradation on internal RAG faithfulness evals. Chunked prefill prevented long 8k prefill jobs from stalling co-located decode iterations, cutting P99 ITL jitter from 142ms down to 38ms under mixed workload pressure.",
	}

	prompts := make([]PromptItem, 0, 2)
	for i, q := range []string{
		"Produce a prioritized architecture review covering KV-cache sizing, chunked prefill tuning, retry-storm mitigation, and CUD vs. frontier API break-even thresholds for this 8k-token workload.",
		"Identify every operational failure mode documented in PM-2026-014 and map each one to a concrete Terraform, Kubernetes Gateway, or vLLM flag change with verification metrics.",
	} {
		rotated := append(append([]string{}, longSections[i:]...), longSections[:i]...)
		body := padToTargetTokens("Long-Context Architecture & Postmortem Corpus:", rotated, 7920)
		body += "\n\nReview Prompt: " + q
		prompts = append(prompts, makePrompt(fmt.Sprintf("long-ctx-%02d", i+1), sys, body, 400))
	}

	return Profile{
		Name:              "long-context",
		Description:       "Long-context RFC/postmortem synthesis (~8,000 input / 400 output tokens)",
		TargetInputTokens: 8000,
		DefaultMaxTokens:  400,
		Prompts:           prompts,
	}
}
