# Security Policy

## Supported Versions

Only the latest release on `main` receives security updates.

## Reporting a Vulnerability

Please report security issues privately to **james.greene@clearspanengineering.com** with reproduction details. Do not open public GitHub issues for suspected vulnerabilities.

## Security Design Notes

- **Zero External Dependencies:** Pure Go 1.24 standard library with zero third-party runtime dependencies, minimizing supply-chain exposure.
- **HTTPS Enforcement:** Remote `--endpoint` targets must use `https://`. Plaintext `http://` is strictly restricted to loopback hosts (`localhost`, `127.0.0.1`, `::1`) for local vLLM/SGLang/Ollama testing and offline `--demo` mode.
- **SSRF Redirect Blocking:** HTTP 3xx redirects are explicitly disabled on the benchmark HTTP client to prevent server-side request forgery (SSRF) and credential leakage to redirected origins.
- **Bounded Reads & Timeouts:** Per-request HTTP timeouts are enforced and every SSE response stream is capped at 10 MiB (`io.LimitReader`). Custom JSONL prompt files are capped at 50 MiB.
- **Credential Hygiene:** Bearer API keys are read strictly from environment variables (`OPENAI_API_KEY` or `--api-key-env`) and are never logged, printed, or serialized into JSON, Markdown, terminal, or SVG reports.
- **Restrictive Output Permissions:** All files written via `--output` and `--svg-out` are created with `0600` (owner read/write only) permissions.
