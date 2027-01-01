package report

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/clearspan-engineering/inference-slo-bench/internal/economics"
	"github.com/clearspan-engineering/inference-slo-bench/internal/metrics"
)

const SchemaVersion = "1.0"

// Report is the top-level benchmark and break-even payload serialized across all renderers.
type Report struct {
	SchemaVersion   string                   `json:"schemaVersion"`
	GeneratedAt     string                   `json:"generatedAt"`
	ToolVersion     string                   `json:"toolVersion"`
	Mode            string                   `json:"mode"` // "demo" or "live"
	Endpoint        string                   `json:"endpoint"`
	Model           string                   `json:"model"`
	WorkloadProfile string                   `json:"workloadProfile"`
	Sweep           metrics.SweepSummary     `json:"sweep"`
	Economics       economics.AnalysisReport `json:"economics"`
}

// New constructs a Report stamped with SchemaVersion 1.0 and UTC timestamp.
func New(toolVersion, mode, endpoint, model, workloadProfile string, sweep metrics.SweepSummary, econ economics.AnalysisReport) Report {
	return Report{
		SchemaVersion:   SchemaVersion,
		GeneratedAt:     time.Now().UTC().Format(time.RFC3339),
		ToolVersion:     toolVersion,
		Mode:            mode,
		Endpoint:        endpoint,
		Model:           model,
		WorkloadProfile: workloadProfile,
		Sweep:           sweep,
		Economics:       econ,
	}
}

// RenderJSON formats the report as indented JSON.
func RenderJSON(r Report) (string, error) {
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return "", fmt.Errorf("marshal report json: %w", err)
	}
	return string(b) + "\n", nil
}

// WriteSecureFile writes content to path with restrictive 0600 permissions.
func WriteSecureFile(path string, content []byte) error {
	return os.WriteFile(path, content, 0o600)
}

func formatIntComma(n int) string {
	neg := n < 0
	if neg {
		n = -n
	}
	s := fmt.Sprintf("%d", n)
	out := addCommas(s)
	if neg {
		return "-" + out
	}
	return out
}

func formatInt64Comma(n int64) string {
	neg := n < 0
	if neg {
		n = -n
	}
	s := fmt.Sprintf("%d", n)
	out := addCommas(s)
	if neg {
		return "-" + out
	}
	return out
}

func addCommas(s string) string {
	if len(s) <= 3 {
		return s
	}
	var b strings.Builder
	rem := len(s) % 3
	if rem > 0 {
		b.WriteString(s[:rem])
		if len(s) > rem {
			b.WriteByte(',')
		}
	}
	for i := rem; i < len(s); i += 3 {
		b.WriteString(s[i : i+3])
		if i+3 < len(s) {
			b.WriteByte(',')
		}
	}
	return b.String()
}

func formatUSD(v float64) string {
	neg := v < 0
	if neg {
		v = -v
	}
	whole := int64(v + 0.5)
	s := "$" + formatInt64Comma(whole)
	if neg {
		return "-" + s
	}
	return s
}

func formatCompactTokens(tokens int64) string {
	switch {
	case tokens >= 1_000_000_000:
		return fmt.Sprintf("%.2fB", float64(tokens)/1_000_000_000.0)
	case tokens >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(tokens)/1_000_000.0)
	case tokens >= 1_000:
		return fmt.Sprintf("%.1fK", float64(tokens)/1_000.0)
	default:
		return fmt.Sprintf("%d", tokens)
	}
}

func formatCompactDaily(n int) string {
	switch {
	case n >= 1_000_000:
		if n%1_000_000 == 0 {
			return fmt.Sprintf("%dM", n/1_000_000)
		}
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000.0)
	case n >= 1_000:
		if n%1_000 == 0 {
			return fmt.Sprintf("%dk", n/1_000)
		}
		return fmt.Sprintf("%.1fk", float64(n)/1_000.0)
	default:
		return fmt.Sprintf("%d", n)
	}
}
