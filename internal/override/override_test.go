package override

import (
	"bytes"
	"strings"
	"testing"

	"github.com/gemmux/gemmux/internal/config"
)

func TestApplyFastPathBypassesValidationWhenNoOverrides(t *testing.T) {
	raw := []byte(`{"temperature":0.1,"temperature":2.0}`)

	out, mutated, err := Apply(raw)
	if err != nil {
		t.Fatalf("expected nil error with no layers, got %v", err)
	}
	if mutated {
		t.Fatalf("expected mutated=false with no layers")
	}
	if !bytes.Equal(out, raw) {
		t.Fatalf("expected raw bytes untouched, got %s", out)
	}

	out, mutated, err = Apply(raw, config.OverrideRules{})
	if err != nil {
		t.Fatalf("expected nil error with empty layer, got %v", err)
	}
	if mutated {
		t.Fatalf("expected mutated=false with empty layer")
	}
	if !bytes.Equal(out, raw) {
		t.Fatalf("expected raw bytes untouched, got %s", out)
	}

	out, mutated, err = Apply(nil, config.OverrideRules{ForceSet: map[string]any{"temperature": 0.2}})
	if err != nil {
		t.Fatalf("expected nil error for empty body, got %v", err)
	}
	if mutated || len(out) != 0 {
		t.Fatalf("expected empty body untouched, got mutated=%v out=%q", mutated, out)
	}
}

func TestApplyRejectsDuplicateKeysAndMalformedJSON(t *testing.T) {
	rules := config.OverrideRules{
		ForceSet: map[string]any{
			"generationConfig.temperature": 0.2,
		},
	}

	tests := []struct {
		name string
		raw  string
	}{
		{
			name: "top-level duplicate key",
			raw:  `{"temperature":0.1,"temperature":2.0}`,
		},
		{
			name: "nested object duplicate key",
			raw:  `{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"generationConfig":{"temperature":0.1,"temperature":2.0}}`,
		},
		{
			name: "duplicate key inside array object",
			raw:  `{"contents":[{"role":"user","parts":[{"text":"a","text":"b"}]}]}`,
		},
		{
			name: "unicode-escaped duplicate key",
			raw:  `{"temper\u0061ture":0.1,"temperature":2.0}`,
		},
		{
			name: "nested unicode-escaped duplicate key",
			raw:  `{"generationConfig":{"temper\u0061ture":0.1,"temperature":2.0}}`,
		},
		{
			name: "trailing JSON object",
			raw:  `{"temperature":0.1}{"temperature":2.0}`,
		},
		{
			name: "trailing garbage tokens",
			raw:  `{"temperature":0.1} trailing`,
		},
		{
			name: "malformed JSON trailing comma",
			raw:  `{"temperature":0.1,}`,
		},
		{
			name: "truncated JSON",
			raw:  `{"temperature":0.1`,
		},
		{
			name: "whitespace-only body",
			raw:  `   `,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			raw := []byte(tc.raw)
			out, mutated, err := Apply(raw, rules)
			if err == nil {
				t.Fatalf("expected error for %s, got nil (out=%s)", tc.name, out)
			}
			if mutated {
				t.Fatalf("expected mutated=false on error")
			}
			if !bytes.Equal(out, raw) {
				t.Fatalf("expected original raw bytes returned on error")
			}
		})
	}
}

func TestApplyRejectsExcessiveNestingDepth(t *testing.T) {
	depth := maxJSONDepth + 5
	raw := []byte(strings.Repeat(`{"a":`, depth) + `1` + strings.Repeat(`}`, depth))
	rules := config.OverrideRules{
		StripPaths: []string{"safetySettings"},
	}

	_, mutated, err := Apply(raw, rules)
	if err == nil {
		t.Fatalf("expected error for nesting depth %d > %d, got nil", depth, maxJSONDepth)
	}
	if mutated {
		t.Fatalf("expected mutated=false on depth error")
	}
}

func TestApplyPreservesKeyOrderAndValidMutations(t *testing.T) {
	// Sibling objects in arrays and nested objects may reuse the same key names.
	raw := []byte(`{"z_first":1,"contents":[{"role":"user","parts":[{"text":"one"},{"text":"two"}]},{"role":"model","parts":[{"text":"ok"}]}],"generationConfig":{"temperature":1.5,"topP":0.9},"secret":"drop-me","a_last":true}`)

	globalRules := config.OverrideRules{
		StripPaths: []string{"secret"},
		DefaultSet: map[string]any{
			"generationConfig.topK":        40,
			"generationConfig.temperature": 0.5, // should NOT overwrite existing 1.5
		},
		ForceSet: map[string]any{
			"generationConfig.temperature": 0.2,
		},
	}
	tokenRules := config.OverrideRules{
		ForceSet: map[string]any{
			"generationConfig.temperature": 0.1, // highest precedence
		},
	}

	out, mutated, err := Apply(raw, globalRules, tokenRules)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !mutated {
		t.Fatalf("expected mutated=true")
	}

	got := string(out)
	if strings.Contains(got, `"secret"`) {
		t.Fatalf("expected secret to be stripped, got %s", got)
	}
	if !strings.Contains(got, `"temperature":0.1`) {
		t.Fatalf("expected token force_set temperature=0.1, got %s", got)
	}
	if !strings.Contains(got, `"topK":40`) {
		t.Fatalf("expected default_set topK=40, got %s", got)
	}

	// Verify unrelated key ordering is preserved (z_first before contents before generationConfig before a_last).
	idxZ := strings.Index(got, `"z_first"`)
	idxContents := strings.Index(got, `"contents"`)
	idxGen := strings.Index(got, `"generationConfig"`)
	idxA := strings.Index(got, `"a_last"`)
	if !(idxZ >= 0 && idxZ < idxContents && idxContents < idxGen && idxGen < idxA) {
		t.Fatalf("expected original key ordering preserved, got %s", got)
	}
}
