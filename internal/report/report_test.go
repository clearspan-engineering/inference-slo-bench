package report

import (
	"encoding/json"
	"encoding/xml"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/clearspan-engineering/inference-slo-bench/internal/economics"
	"github.com/clearspan-engineering/inference-slo-bench/internal/metrics"
	"github.com/clearspan-engineering/inference-slo-bench/internal/workload"
)

func sampleReport(t *testing.T) Report {
	t.Helper()
	sweep := metrics.SweepSummary{
		SLOTargets:                  workload.DefaultSLO(),
		MaxSLOConcurrency:           8,
		FirstViolationConcurrency:   16,
		SustainableGoodputReqPerSec: 1.15,
		SustainableGoodputTokPerSec: 402.5,
		KneeTTFTP50Ms:               205,
		KneeTTFTP95Ms:               238,
		KneeTPOTP50Ms:               20.5,
		KneeTPOTP95Ms:               22.8,
		AvgInputTokens:              2400,
		AvgOutputTokens:             350,
		Levels: []metrics.LevelSummary{
			{
				Concurrency:      1,
				TotalRequests:    4,
				SuccessRequests:  4,
				SLOPassRequests:  4,
				SLOAttainmentPct: 100,
				GoodputReqPerSec: 0.42,
				TTFT:             metrics.Percentiles{P50: 55, P95: 62},
				TPOT:             metrics.Percentiles{P50: 12, P95: 13},
				ITL:              metrics.Percentiles{P95: 14},
				E2E:              metrics.Percentiles{P95: 2300},
				LevelSLOPass:     true,
			},
			{
				Concurrency:      8,
				TotalRequests:    8,
				SuccessRequests:  8,
				SLOPassRequests:  8,
				SLOAttainmentPct: 100,
				GoodputReqPerSec: 1.15,
				TTFT:             metrics.Percentiles{P50: 205, P95: 238},
				TPOT:             metrics.Percentiles{P50: 20.5, P95: 22.8},
				ITL:              metrics.Percentiles{P95: 24.1},
				E2E:              metrics.Percentiles{P95: 7350},
				LevelSLOPass:     true,
			},
			{
				Concurrency:      16,
				TotalRequests:    16,
				SuccessRequests:  16,
				SLOPassRequests:  0,
				SLOAttainmentPct: 0,
				GoodputReqPerSec: 0,
				TTFT:             metrics.Percentiles{P50: 560, P95: 615},
				TPOT:             metrics.Percentiles{P50: 44, P95: 48},
				ITL:              metrics.Percentiles{P95: 51},
				E2E:              metrics.Percentiles{P95: 16200},
				LevelSLOPass:     false,
				BreachReasons:    []string{"TTFT P95 615.0ms > 500ms", "TPOT P95 48.0ms > 40ms"},
			},
		},
	}

	econ, err := economics.Analyze(economics.DefaultCatalog(), economics.AnalysisInput{
		GPUProfileID:          "gke-l4-4x",
		TargetAPIID:           "claude-sonnet",
		SustainableGoodputRPS: 1.15,
		AvgInputTokens:        2400,
		AvgOutputTokens:       350,
		DailyRequests:         50_000,
		HeadroomFactor:        1.4,
		PeakToAvgRatio:        2.0,
		MinReplicas:           2,
	})
	if err != nil {
		t.Fatalf("economics.Analyze failed: %v", err)
	}
	return New("v0.1.0", "demo", "http://127.0.0.1:8080/v1/chat/completions", "meta-llama/Llama-3.1-70B-Instruct & <test>", "enterprise-rag", sweep, econ)
}

func TestRenderJSONSchemaVersion(t *testing.T) {
	rep := sampleReport(t)
	raw, err := RenderJSON(rep)
	if err != nil {
		t.Fatalf("RenderJSON error = %v", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		t.Fatalf("unmarshal json error = %v", err)
	}
	if parsed["schemaVersion"] != "1.0" {
		t.Errorf("schemaVersion = %v, want 1.0", parsed["schemaVersion"])
	}
}

func TestRenderTerminalAndMarkdown(t *testing.T) {
	rep := sampleReport(t)

	termPlain := RenderTerminal(rep, false)
	if strings.Contains(termPlain, "\033[") {
		t.Error("expected no ANSI codes when useColor=false")
	}
	if !strings.Contains(termPlain, "KNEE*") || !strings.Contains(termPlain, "SELF_HOST_GPU") {
		t.Errorf("terminal output missing expected sections:\n%s", termPlain)
	}

	termColor := RenderTerminal(rep, true)
	if !strings.Contains(termColor, "\033[") {
		t.Error("expected ANSI codes when useColor=true")
	}

	md := RenderMarkdown(rep)
	if !strings.Contains(md, "# LLM Inference SLO & GPU Break-Even Report") || !strings.Contains(md, "| Concurrency |") {
		t.Errorf("markdown output missing expected structure:\n%s", md)
	}
}

func TestRenderSVGWellFormedXML(t *testing.T) {
	rep := sampleReport(t)
	svg := RenderSVG(rep)

	dec := xml.NewDecoder(strings.NewReader(svg))
	var tokenCount int
	for {
		_, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("generated SVG is not valid XML: %v\n%s", err, svg)
		}
		tokenCount++
	}
	if tokenCount < 20 {
		t.Errorf("expected rich SVG DOM, got only %d XML tokens", tokenCount)
	}
	if !strings.Contains(svg, "KNEE (C=8)") || !strings.Contains(svg, "Break-Even") {
		t.Errorf("SVG missing expected knee or break-even annotations")
	}
}

func TestWriteSecureFilePermissions(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "out.svg")
	if err := WriteSecureFile(path, []byte("<svg/>")); err != nil {
		t.Fatalf("WriteSecureFile error = %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat error = %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("file permissions = %o, want 0600", perm)
	}
}
