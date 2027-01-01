package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCLIVersion(t *testing.T) {
	var out, errBuf bytes.Buffer
	code := run([]string{"--version"}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr=%s)", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "inference-slo-bench") {
		t.Errorf("unexpected version output: %q", out.String())
	}
}

func TestCLIDemoJSONAndSVG(t *testing.T) {
	dir := t.TempDir()
	svgPath := filepath.Join(dir, "bench.svg")
	outPath := filepath.Join(dir, "report.json")

	var out, errBuf bytes.Buffer
	code := run([]string{
		"--demo",
		"--format", "json",
		"--output", outPath,
		"--svg-out", svgPath,
		"--fail-on-slo",
		"--target-concurrency", "8",
	}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0 (stderr=%s)", code, errBuf.String())
	}

	raw, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read json output: %v", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("parse json output: %v", err)
	}
	if parsed["schemaVersion"] != "1.0" {
		t.Errorf("schemaVersion = %v, want 1.0", parsed["schemaVersion"])
	}

	svgInfo, err := os.Stat(svgPath)
	if err != nil {
		t.Fatalf("stat svg: %v", err)
	}
	if svgInfo.Mode().Perm() != 0o600 {
		t.Errorf("svg perms = %o, want 0600", svgInfo.Mode().Perm())
	}
}

func TestCLIFailOnSLOTargetConcurrencyExit2(t *testing.T) {
	var out, errBuf bytes.Buffer
	code := run([]string{
		"--demo",
		"--concurrency", "8,16",
		"--fail-on-slo",
		"--target-concurrency", "16",
		"--format", "markdown",
	}, &out, &errBuf)
	if code != 2 {
		t.Fatalf("exit code = %d, want 2 (stderr=%s)", code, errBuf.String())
	}
	if !strings.Contains(errBuf.String(), "SLO gate failed") {
		t.Errorf("expected SLO gate failure message, got: %s", errBuf.String())
	}
}

func TestCLIRemoteHTTPRejected(t *testing.T) {
	var out, errBuf bytes.Buffer
	code := run([]string{
		"--endpoint", "http://api.example.com/v1/chat/completions",
		"--model", "llama-3",
	}, &out, &errBuf)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if !strings.Contains(errBuf.String(), "https://") {
		t.Errorf("expected https enforcement error, got: %s", errBuf.String())
	}
}
