# Architecture & Methodology

`inference-slo-bench` is a single-binary, zero-dependency Go 1.24 tool engineered to answer two linked production AI questions with measured data:

1. **Streaming SLO Capacity:** What is the maximum concurrency ("Knee of the Curve") and sustainable SLO-compliant **Goodput** (req/s and output tok/s) an LLM serving stack achieves before P95 TTFT or P95 TPOT breaches interactive UX budgets?
2. **Infrastructure FinOps Break-Even:** At what exact daily request volume and monthly token volume does self-hosting GPUs on GKE or EKS (with realistic diurnal peak and HA headroom) become cheaper than frontier APIs?

---

## C4 Level 1: System Context

```mermaid
flowchart LR
    eng["Platform / AI Infra Engineer\n(CLI or GitHub Actions CI)"]
    bench["inference-slo-bench\n(Single Static Go Binary)"]
    target["OpenAI-Compatible LLM Endpoint\n(vLLM / SGLang / GKE Inference Gateway /\nOllama / LiteLLM / OpenAI / Gemini)"]
    reports["Decision Artifacts\n(Terminal, PR Markdown, JSON v1.0,\nDark-Themed SVG Chart)"]

    eng -->|"Configures workload, SLOs,\nGPU & API presets"| bench
    bench -->|"Concurrent HTTPS SSE\nPOST /v1/chat/completions"| target
    target -->|"Token-by-token SSE chunks\n+ usage metadata"| bench
    bench -->|"Writes 0600 reports &\nCI exit code (0/1/2)"| reports
```

---

## C4 Level 2: Container & Execution Topology

```mermaid
flowchart TD
    cli["CLI Entrypoint\ncmd/inference-slo-bench"]
    wl["Workload Loader\ninternal/workload"]
    demo["Offline Demo Server\ninternal/demo (httptest SSE)"]
    run["Concurrent SSE Load Generator\ninternal/runner"]
    met["Percentile & Knee Aggregator\ninternal/metrics"]
    econ["GPU vs. API Break-Even Engine\ninternal/economics"]
    rep["Multi-Format Renderers\ninternal/report"]

    cli --> wl
    cli -. "--demo mode" .-> demo
    cli --> run
    wl -->|"Prompts + SLO targets"| run
    run <-->|"Loopback HTTP (--demo)\nor Remote HTTPS"| demo
    run -->|"Per-request TTFT, TPOT,\nITL, E2E, SLO pass/fail"| met
    met -->|"Knee concurrency &\nsustainable goodput"| econ
    met --> rep
    econ --> rep
```

---

## C4 Level 3: Component Internals

```mermaid
flowchart LR
    subgraph runner["internal/runner"]
        val["ValidateEndpoint\n(HTTPS remote, loopback HTTP)"]
        client["Hardened http.Client\n(No 3xx redirects, 10 MiB cap)"]
        pool["Bounded Worker Pool\n(C goroutines per level)"]
        sse["ParseSSEStream\n(bufio.Scanner + monotonic clock)"]
        val --> client --> pool --> sse
    end

    subgraph metrics["internal/metrics"]
        pct["Linear-Interpolation Percentiles\n(P50 / P90 / P95 / P99)"]
        knee["Knee-of-the-Curve Detector\n(Max C with LevelSLOPass=true)"]
        pct --> knee
    end

    subgraph economics["internal/economics"]
        cat["PricingCatalog\n(6 GPU presets + 5 Frontier APIs)"]
        step["Step-Function Replica Sizer\n(Diurnal peak + HA headroom)"]
        solver["Analytical Break-Even Solver\n(On-Demand & Spot/CUD)"]
        cat --> step --> solver
    end

    sse --> pct
    knee --> step
```

---

## Streaming SSE Measurement Methodology

Every request dispatches `POST /v1/chat/completions` with `"stream": true` and `"stream_options": {"include_usage": true}`.

### Per-Request Timings

Let $t_0$ be the timestamp immediately prior to HTTP request dispatch, $t_1$ be the arrival time of the first SSE chunk containing a non-empty token delta (`content`, `reasoning_content`, or `tool_calls`), $t_k$ be the arrival time of the $k$-th token-bearing chunk ($k = 1 \dots N$), and $t_{\text{end}}$ be stream termination (`data: [DONE]` or EOF):

- **Time to First Token (TTFT):**
  $$\text{TTFT} = (t_1 - t_0) \text{ in ms}$$
- **Inter-Token Latency (ITL):**
  $$\text{ITL}_i = (t_i - t_{i-1}) \quad \forall\, i \in \{2 \dots N\}$$
- **Time Per Output Token (TPOT):**
  $$\text{TPOT} = \frac{t_N - t_1}{\max(1,\, C_{\text{out}} - 1)}$$
  where $C_{\text{out}}$ is `usage.completion_tokens` if reported by the serving engine, otherwise $N$.
- **End-to-End Latency (E2E):**
  $$\text{E2E} = (t_{\text{end}} - t_0) \text{ in ms}$$

### Per-Request SLO & Goodput

A request passes its SLO if and only if:
1. HTTP status is `2xx` with zero transport or stream parse errors.
2. $\text{TTFT} \le \text{SLO}_{\text{TTFT}}$ (default `500ms`).
3. $\text{TPOT} \le \text{SLO}_{\text{TPOT}}$ (default `40ms`, corresponding to $\ge 25$ tokens/sec).
4. $\text{E2E} \le \text{SLO}_{\text{E2E}}$ (when configured $> 0$, default `8000ms`).

For a concurrency level $C$ completing in wall-clock duration $T_C$ seconds with $S_{\text{pass}}$ SLO-compliant requests:

$$\text{Goodput}_{\text{req/s}}(C) = \frac{S_{\text{pass}}}{T_C}, \qquad \text{Goodput}_{\text{tok/s}}(C) = \frac{\sum_{r \in \text{pass}} C_{\text{out}}(r)}{T_C}$$

A concurrency level passes overall (`LevelSLOPass = true`) when error rate $\le 1\%$ and P95 TTFT, P95 TPOT, and P95 E2E all remain within their SLO thresholds. The **Knee of the Curve** is the highest concurrency level where `LevelSLOPass = true`.

---

## Self-Hosted GPU vs. Frontier API Break-Even Math

Given sustainable single-replica SLO goodput $G$ (req/s), diurnal peak-to-average ratio $P$ (default `2.0`), HA/burst headroom multiplier $H$ (default `1.4`), and minimum HA replicas $R_{\min}$ (default `2`):

1. **Sustainable Daily Capacity per Replica:**
   $$D_{\text{cap}} = \frac{G \times 86{,}400}{P \times H}$$

2. **Required Replicas at Daily Request Volume $D$ (Step Function):**
   $$R(D) = \max\!\left(R_{\min},\; \left\lceil \frac{D}{D_{\text{cap}}} \right\rceil\right)$$

3. **Self-Hosted Monthly GPU Spend (730 hrs/month):**
   $$C_{\text{GPU}}(D) = R(D) \times (\text{HourlyRate}_{\text{GPU}} \times 730)$$

4. **Frontier API Monthly Spend (30 days/month):**
   $$c_{\text{req}} = \frac{\bar{T}_{\text{in}} \cdot p_{\text{in}} + \bar{T}_{\text{out}} \cdot p_{\text{out}}}{10^6}, \qquad C_{\text{API}}(D) = 30 \cdot D \cdot c_{\text{req}}$$

5. **Exact Break-Even Daily Request Volume ($D_{\text{BE}}$):**
   - Break-even is reachable if and only if a single fully-utilized replica beats the API unit cost:
     $$30 \cdot D_{\text{cap}} \cdot c_{\text{req}} \ge \text{HourlyRate}_{\text{GPU}} \times 730$$
   - When reachable, the break-even threshold is:
     $$D_{\text{BE}} = \left\lceil \frac{R_{\min} \times (\text{HourlyRate}_{\text{GPU}} \times 730)}{30 \cdot c_{\text{req}}} \right\rceil$$

6. **Executive Recommendation Band at Target Daily Volume $D^*$:**
   - `SELF_HOST_GPU`: $C_{\text{GPU}}(D^*) \le 0.85 \cdot C_{\text{API}}(D^*)$ (at least 15% TCO savings)
   - `HYBRID_SPILLOVER`: $0.85 < C_{\text{GPU}}(D^*) / C_{\text{API}}(D^*) \le 1.15$ (run steady baseline on CUD GPUs, burst diurnal peaks to API)
   - `STAY_ON_API`: $C_{\text{GPU}}(D^*) > 1.15 \cdot C_{\text{API}}(D^*)$, break-even unreachable, or zero SLO-compliant goodput.

---

## Security Controls

- **Zero External Dependencies:** Pure Go 1.24 standard library (`go.mod` contains zero `require` directives).
- **HTTPS-Only Remote Endpoints:** Plaintext `http://` is strictly restricted to loopback (`localhost`, `127.0.0.1`, `::1`).
- **SSRF Redirect Blocking:** Custom `CheckRedirect` immediately aborts HTTP `3xx` redirects.
- **Bounded Reads:** Every SSE body is capped at 10 MiB; custom JSONL prompt files are capped at 50 MiB.
- **Restrictive File Output:** `--output` and `--svg-out` files are written with `0600` permissions.
