package workload

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBuiltinProfilesTokenBudgets(t *testing.T) {
	cases := []struct {
		name      string
		minInput  int
		maxInput  int
		wantOut   int
		minLength int
	}{
		{"short-chat", 200, 350, 180, 4},
		{"enterprise-rag", 2200, 2700, 350, 4},
		{"agent-tool-call", 1050, 1450, 140, 4},
		{"long-context", 7800, 8400, 400, 2},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p, err := GetProfile(tc.name)
			if err != nil {
				t.Fatalf("GetProfile(%q) error = %v", tc.name, err)
			}
			if len(p.Prompts) < tc.minLength {
				t.Fatalf("expected at least %d prompts, got %d", tc.minLength, len(p.Prompts))
			}
			if p.DefaultMaxTokens != tc.wantOut {
				t.Errorf("DefaultMaxTokens = %d, want %d", p.DefaultMaxTokens, tc.wantOut)
			}
			for _, item := range p.Prompts {
				if item.EstInputTokens < tc.minInput || item.EstInputTokens > tc.maxInput {
					t.Errorf("prompt %s EstInputTokens = %d, want range [%d, %d]",
						item.ID, item.EstInputTokens, tc.minInput, tc.maxInput)
				}
			}
		})
	}
}

func TestGetProfileUnknown(t *testing.T) {
	if _, err := GetProfile("nonexistent"); err == nil {
		t.Fatal("expected error for unknown profile")
	}
}

func TestParseConcurrencies(t *testing.T) {
	levels, err := ParseConcurrencies("16, 1, 8, 4, 8")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := []int{1, 4, 8, 16}
	if len(levels) != len(want) {
		t.Fatalf("got %v, want %v", levels, want)
	}
	for i := range want {
		if levels[i] != want[i] {
			t.Errorf("index %d: got %d, want %d", i, levels[i], want[i])
		}
	}

	for _, bad := range []string{"", "0,4", "-2,8", "abc", "2000"} {
		if _, err := ParseConcurrencies(bad); err == nil {
			t.Errorf("expected error for %q, got nil", bad)
		}
	}
}

func TestParseJSONL(t *testing.T) {
	input := `
{"id":"p1","system":"Be brief","prompt":"Explain KV cache","max_tokens":120}
{"messages":[{"role":"system","content":"Sys"},{"role":"user","content":"Hello from messages"}]}
`
	items, err := ParseJSONL(strings.NewReader(input), 200)
	if err != nil {
		t.Fatalf("ParseJSONL failed: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("got %d items, want 2", len(items))
	}
	if items[0].ID != "p1" || items[0].MaxOutputTokens != 120 {
		t.Errorf("unexpected first item: %+v", items[0])
	}
	if items[1].ID != "custom-002" || items[1].System != "Sys" || items[1].User != "Hello from messages" || items[1].MaxOutputTokens != 200 {
		t.Errorf("unexpected second item: %+v", items[1])
	}
}

func TestLoadJSONLFromFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "prompts.jsonl")
	data := `{"id":"file-1","prompt":"Test prompt for RAG","max_tokens":100}` + "\n"
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatalf("write temp file: %v", err)
	}

	items, err := LoadJSONL(path, 256)
	if err != nil {
		t.Fatalf("LoadJSONL failed: %v", err)
	}
	if len(items) != 1 || items[0].ID != "file-1" || items[0].EstInputTokens <= 0 {
		t.Fatalf("unexpected items: %+v", items)
	}
}

func TestSLOValidation(t *testing.T) {
	if err := DefaultSLO().Validate(); err != nil {
		t.Fatalf("DefaultSLO should be valid: %v", err)
	}
	if err := (SLOTargets{TTFTMs: 0, TPOTMs: 40}).Validate(); err == nil {
		t.Error("expected error for zero TTFT")
	}
	if err := (SLOTargets{TTFTMs: 500, TPOTMs: -1}).Validate(); err == nil {
		t.Error("expected error for negative TPOT")
	}
}
