// Package override implements order-preserving JSONPath / dot-path parameter
// governance (force_set, default_set, strip_paths) across global, channel, and
// client-token scopes.
package override

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"

	"github.com/gemmux/gemmux/internal/config"
)

const maxJSONDepth = 512

// HasAny returns true if at least one of the provided OverrideRules contains rules.
// Used by the gateway Fast-Path check to skip JSON parsing entirely when empty.
func HasAny(layers ...config.OverrideRules) bool {
	for _, l := range layers {
		if !l.IsEmpty() {
			return true
		}
	}
	return false
}

// Apply merges override layers in precedence order (lowest to highest, e.g.
// Global -> Channel -> Token) onto raw JSON bytes without re-sorting unrelated keys.
func Apply(raw []byte, layers ...config.OverrideRules) ([]byte, bool, error) {
	if len(raw) == 0 || !HasAny(layers...) {
		return raw, false, nil
	}
	if err := validateNoDuplicateKeys(raw); err != nil {
		return raw, false, err
	}

	out := raw
	mutated := false

	for _, layer := range layers {
		if layer.IsEmpty() {
			continue
		}
		// 1. Blacklist strip first so force_set can re-inject sanitized values if needed.
		for _, path := range layer.StripPaths {
			if path == "" {
				continue
			}
			if gjson.GetBytes(out, path).Exists() {
				next, err := sjson.DeleteBytes(out, path)
				if err != nil {
					return raw, false, err
				}
				out = next
				mutated = true
			}
		}

		// 2. Default inject (only if field is absent).
		for path, val := range layer.DefaultSet {
			if path == "" {
				continue
			}
			if !gjson.GetBytes(out, path).Exists() {
				next, err := sjson.SetBytes(out, path, val)
				if err != nil {
					return raw, false, err
				}
				out = next
				mutated = true
			}
		}

		// 3. Force overwrite.
		for path, val := range layer.ForceSet {
			if path == "" {
				continue
			}
			next, err := sjson.SetBytes(out, path, val)
			if err != nil {
				return raw, false, err
			}
			out = next
			mutated = true
		}
	}

	return out, mutated, nil
}

// validateNoDuplicateKeys streams raw JSON using encoding/json.Decoder to reject
// duplicate keys at any nesting depth (including Unicode-escaped collisions and
// objects inside arrays), excessive nesting, malformed syntax, and trailing tokens.
func validateNoDuplicateKeys(raw []byte) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()

	tok, err := dec.Token()
	if err != nil {
		return fmt.Errorf("invalid JSON payload: %w", err)
	}
	if err := validateJSONValue(dec, tok, 0); err != nil {
		return err
	}

	extraTok, err := dec.Token()
	if err != io.EOF {
		if err != nil {
			return fmt.Errorf("invalid trailing JSON data: %w", err)
		}
		return fmt.Errorf("unexpected trailing JSON token %v", extraTok)
	}
	return nil
}

func validateJSONValue(dec *json.Decoder, tok json.Token, depth int) error {
	if depth > maxJSONDepth {
		return fmt.Errorf("JSON nesting depth exceeds limit (%d)", maxJSONDepth)
	}

	delim, ok := tok.(json.Delim)
	if !ok {
		return nil
	}

	switch delim {
	case '{':
		seen := make(map[string]struct{})
		for dec.More() {
			keyTok, err := dec.Token()
			if err != nil {
				return fmt.Errorf("invalid JSON object key: %w", err)
			}
			key, ok := keyTok.(string)
			if !ok {
				return fmt.Errorf("expected string JSON key, got %T", keyTok)
			}
			if _, exists := seen[key]; exists {
				return fmt.Errorf("duplicate JSON key %q", key)
			}
			seen[key] = struct{}{}

			valTok, err := dec.Token()
			if err != nil {
				return fmt.Errorf("invalid JSON value for key %q: %w", key, err)
			}
			if err := validateJSONValue(dec, valTok, depth+1); err != nil {
				return err
			}
		}
		endTok, err := dec.Token()
		if err != nil {
			return fmt.Errorf("unterminated JSON object: %w", err)
		}
		if endDelim, ok := endTok.(json.Delim); !ok || endDelim != '}' {
			return fmt.Errorf("expected closing '}', got %v", endTok)
		}
		return nil

	case '[':
		for dec.More() {
			elemTok, err := dec.Token()
			if err != nil {
				return fmt.Errorf("invalid JSON array element: %w", err)
			}
			if err := validateJSONValue(dec, elemTok, depth+1); err != nil {
				return err
			}
		}
		endTok, err := dec.Token()
		if err != nil {
			return fmt.Errorf("unterminated JSON array: %w", err)
		}
		if endDelim, ok := endTok.(json.Delim); !ok || endDelim != ']' {
			return fmt.Errorf("expected closing ']', got %v", endTok)
		}
		return nil

	default:
		return fmt.Errorf("unexpected JSON delimiter %q", delim)
	}
}
