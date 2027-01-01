# inference-slo-bench

[![CI](https://github.com/clearspan-engineering/inference-slo-bench/actions/workflows/ci.yml/badge.svg)](https://github.com/clearspan-engineering/inference-slo-bench/actions/workflows/ci.yml)
[![License](https://img.shields.io/badge/License-Apache_2.0-blue.svg)](LICENSE)
![Go](https://img.shields.io/badge/Go-1.24-00ADD8?logo=go&logoColor=white)

> **Zero-dependency Go LLM Streaming SLO Benchmarker & Self-Hosted GPU vs. Frontier API Break-Even Calculator.**

Built by [Clearspan Engineering](https://clearspanengineering.com) to answer the #1 CTO and VP Engineering AI infrastructure question with measured production data:

> *"What is our real P95 TTFT, TPOT, and goodput under SLO—and at what daily request volume does self-hosting on GKE/EKS GPUs beat frontier APIs?"*

```mermaid
flowchart LR
    eng["Platform / AI Infra Engineer\n(CLI or CI Pipeline)"]
    bench["inference-slo-bench\n(Zero-Dependency Go Binary)"]
    llm["OpenAI-Compatible LLM Endpoint\n(vLLM / SGLang / GKE Inference Gateway /\nOllama / LiteLLM / OpenAI / Gemini)"]
    out["Executive Outputs\n(Terminal, PR Markdown, JSON v1.0,\nStandalone SVG Chart)"]

    eng -->|"Workload profile, SLOs,\nGPU & API presets"| bench
    bench -->|"Concurrent HTTPS SSE\nPOST /v1/chat/completions"| llm
    llm -->|"Streaming token chunks\n& usage telemetry"| bench
    bench -->|"Knee goodput, break-even\n& CI gate (exit 0/2)"| out
```

## Key Capabilities

- **Streaming SSE Telemetry (`internal/runner`):** Pure Go stdlib load generator targeting any OpenAI-compatible `POST /v1/chat/completions` (`stream: true`, `stream_options: {"include_usage": true}`) endpoint. Measures exact **TTFT**, **TPOT**, **ITL (Inter-Token Latency)**, **E2E Latency**, **Output Tokens/sec**, and per-request **SLO Goodput**.
- **Enterprise Workload Profiles (`internal/workload`):** Built-in realistic prompt suites—`short-chat` (~250 in / 180 out), `enterprise-rag` (~2,400 in / 350 out), `agent-tool-call` (~1,200 in / 140 out), and `long-context` (~8,000 in / 400 out)—plus custom `--prompts <file.jsonl>` datasets.
- **Exact Percentiles & Knee Detection (`internal/metrics`):** Linear-interpolation P50/P90/P95/P99 latency distributions and automatic detection of the **Max SLO-Compliant Concurrency ("Knee of the Curve")** where KV-cache saturation breaks TTFT or TPOT budgets.
- **GPU vs. Frontier API Break-Even Engine (`internal/economics`):** Transparent built-in pricing presets for GKE/EKS GPUs (`gke-l4-1x`, `gke-l4-4x`, `gke-a100-80gb-1x`, `gke-h100-80gb-1x`, `eks-g6e-xl-l40s`, `eks-p5-h100`, On-Demand & Spot/CUD) and Frontier APIs (`gemini-2.5-flash`, `gemini-2.5-pro`, `claude-sonnet`, `gpt-4o`, `gpt-4o-mini`). Models diurnal peak-to-average spikes, HA headroom (`1.4x`), step-function replica scaling (`1k` → `1M` req/day), exact break-even daily requests/tokens, and outputs `STAY_ON_API`, `HYBRID_SPILLOVER`, or `SELF_HOST_GPU`.
- **Four Crisp Renderers (`internal/report`):** ANSI terminal tables (honoring `NO_COLOR`/TTY), executive RFC/PR Markdown, `schemaVersion: "1.0"` JSON, and standalone dark-themed **SVG charts** plotting both Latency/Goodput vs. Concurrency and GPU vs. Frontier API Break-Even curves.
- **Instant Offline Demo (`internal/demo`):** Run `--demo` with zero GPUs or API keys—spins up an in-process streaming SSE mock vLLM server modeling realistic continuous-batching and KV-cache queuing saturation in ~2 seconds.

## Quickstart

```bash
make build

# 1. Run instant offline demo (~2s, zero GPUs or API keys required) + generate SVG chart
./bin/inference-slo-bench --demo --svg-out /tmp/inference-demo.svg

# 2. Export an executive RFC Markdown report comparing GKE A100 Spot/CUD vs. GPT-4o
./bin/inference-slo-bench --demo \
  --gpu-profile gke-a100-80gb-1x \
  --use-spot \
  --compare-api gpt-4o \
  --daily-requests 100000 \
  --format markdown \
  --output /tmp/break-even-rfc.md

# 3. Benchmark a live vLLM / SGLang / GKE Inference Gateway endpoint with custom JSONL prompts
export OPENAI_API_KEY="sk-..."
./bin/inference-slo-bench \
  --endpoint https://vllm.internal.example.com/v1/chat/completions \
  --model meta-llama/Llama-3.1-70B-Instruct \
  --prompts examples/rag-prompts.jsonl \
  --concurrency 1,4,8,16 \
  --requests 16 \
  --slo-ttft-ms 500 \
  --slo-tpot-ms 40 \
  --gpu-profile gke-h100-80gb-1x \
  --compare-api claude-sonnet \
  --daily-requests 50000 \
  --svg-out /tmp/vllm-slo.svg

# 4. Enforce a concurrency SLO CI gate (exits 2 if C=8 violates TTFT/TPOT/E2E SLO)
./bin/inference-slo-bench --demo \
  --fail-on-slo \
  --target-concurrency 8 \
  --format json
```

## CLI Reference

| Flag | Default | Description |
|---|---|---|
| `--demo` | `false` | Run offline demo with in-process streaming SSE mock vLLM server |
| `--endpoint` | `""` | OpenAI-compatible base URL or `/v1/chat/completions` URL (HTTPS required for remote) |
| `--model` | `""` | Model ID sent in completion requests |
| `--profile` | `enterprise-rag` | Built-in workload: `short-chat`, `enterprise-rag`, `agent-tool-call`, `long-context` |
| `--prompts` | `""` | Custom JSONL prompt file path (overrides `--profile`) |
| `--concurrency` | `1,4,8,16` | Comma-separated concurrency sweep levels (`1,4,8,16,24` in `--demo`) |
| `--requests` | `0` (auto) | Requests per concurrency level |
| `--max-tokens` | `0` (profile) | Override `max_tokens` per request |
| `--slo-ttft-ms` | `500` | P95 TTFT SLO limit in ms |
| `--slo-tpot-ms` | `40` | P95 TPOT SLO limit in ms |
| `--slo-e2e-ms` | `8000` | P95 E2E latency SLO limit in ms (`0` disables E2E gate) |
| `--api-key-env` | `OPENAI_API_KEY` | Environment variable holding Bearer API key |
| `--gpu-profile` | `gke-l4-4x` | GPU preset (`gke-l4-1x`, `gke-l4-4x`, `gke-a100-80gb-1x`, `gke-h100-80gb-1x`, `eks-g6e-xl-l40s`, `eks-p5-h100`) |
| `--compare-api` | `claude-sonnet` | Target Frontier API (`claude-sonnet`, `gpt-4o`, `gpt-4o-mini`, `gemini-2.5-pro`, `gemini-2.5-flash`) |
| `--daily-requests` | `50000` | Target daily request volume for TCO recommendation |
| `--headroom` | `1.4` | HA & burst capacity headroom multiplier |
| `--peak-to-avg` | `2.0` | Diurnal peak-to-average traffic ratio |
| `--min-replicas` | `2` | Minimum GPU replicas for high availability |
| `--use-spot` | `false` | Evaluate active recommendation with Spot/CUD hourly GPU rates |
| `--gpu-hourly` | `0` | Override active GPU hourly USD rate |
| `--pricing-file` | `""` | JSON file overriding GPU/API pricing presets |
| `--format` | `terminal` | Report format: `terminal`, `markdown`, `json` |
| `--output` | `""` | Write primary report to file (mode `0600`) |
| `--svg-out` | `""` | Write standalone dark-themed SVG chart to file (mode `0600`) |
| `--fail-on-slo` | `false` | Exit `2` if max SLO goodput is `0` or `--target-concurrency` breaches SLO |
| `--target-concurrency` | `0` | Concurrency level enforced by `--fail-on-slo` |
| `--version` | `false` | Print version and exit |

### Exit Codes

| Exit Code | Meaning |
|---:|---|
| `0` | Benchmark completed (and SLO gate passed when `--fail-on-slo` is set) |
| `1` | CLI usage, config validation, security policy, or I/O error |
| `2` | SLO CI gate failed (`--fail-on-slo` with zero compliant goodput or breached `--target-concurrency`) |

## Architecture & Security

- See [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) for C4 Level 1/2/3 Mermaid diagrams, SSE timing equations, and break-even sizing formulas.
- See [SECURITY.md](SECURITY.md) for vulnerability reporting and security hardening details (HTTPS enforcement on remote hosts, 3xx SSRF redirect blocking, 10 MiB response caps, and `0600` output permissions).

## License

Apache License 2.0 — see [LICENSE](LICENSE).

---

### Maintained by [Clearspan Engineering](https://clearspanengineering.com)

Free to self-host under Apache License 2.0 with zero vendor lock-in. Need GKE/EKS inference architecture reviews, vLLM/SGLang SLO tuning, or AI FinOps capacity modeling? Contact James Greene at [james.greene@clearspanengineering.com](mailto:james.greene@clearspanengineering.com).
