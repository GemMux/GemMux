// Package override implements order-preserving JSONPath / dot-path parameter
// governance (force_set, default_set, strip_paths) across global, channel, and
// client-token scopes.
package override

import (
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"

	"github.com/gemmux/gemmux/internal/config"
)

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
