package admin

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/gemmux/gemmux/internal/config"
)

// RedactedSecret is the fixed sentinel string returned in place of secret fields
// by Admin API config endpoints and preserved on write during PUT merges.
const RedactedSecret = "__REDACTED__"

var kvDSNSecretRe = regexp.MustCompile(`(?i)(^|\s)(?:password|user)=(?:'(?:\\'|[^'])*'|"(?:\\"|[^"])*"|\S+)`)

func maskSecret(v string) string {
	if strings.TrimSpace(v) == "" {
		return ""
	}
	return RedactedSecret
}

// sanitizeURLOrDSN strips embedded userinfo credentials (and query/fragment
// parameters) from URLs and strips user/password pairs from libpq key=value
// DSNs while keeping host and path details readable.
func sanitizeURLOrDSN(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if idx := strings.Index(trimmed, "://"); idx > 0 {
		u, err := url.Parse(trimmed)
		if err != nil || u.Scheme == "" {
			return trimmed[:idx+3] + RedactedSecret
		}
		cloned := *u
		cloned.User = nil
		cloned.RawQuery = ""
		cloned.ForceQuery = false
		cloned.Fragment = ""
		return cloned.String()
	}
	if kvDSNSecretRe.MatchString(trimmed) {
		cleaned := kvDSNSecretRe.ReplaceAllString(trimmed, "$1")
		return strings.Join(strings.Fields(cleaned), " ")
	}
	return trimmed
}

// redactConfig returns a deep-cloned copy of src with all secret fields masked
// using RedactedSecret and all DSN, Redis, proxy, and webhook URLs stripped of
// embedded credentials. It never mutates src.
func redactConfig(src *config.Config) (*config.Config, error) {
	if src == nil {
		return nil, nil
	}
	out, err := src.Clone()
	if err != nil {
		return nil, err
	}

	out.Server.AdminSecret = maskSecret(out.Server.AdminSecret)
	out.Storage.PostgresDSN = sanitizeURLOrDSN(out.Storage.PostgresDSN)
	out.Storage.RedisURL = sanitizeURLOrDSN(out.Storage.RedisURL)

	for i := range out.Upstreams.AIStudio {
		ch := &out.Upstreams.AIStudio[i]
		ch.BaseURL = sanitizeURLOrDSN(ch.BaseURL)
		ch.ProxyURL = sanitizeURLOrDSN(ch.ProxyURL)
		for j := range ch.Keys {
			ch.Keys[j].APIKey = maskSecret(ch.Keys[j].APIKey)
		}
		redactWebhooks(ch.Budget.Webhooks)
	}

	for i := range out.Upstreams.Vertex {
		ch := &out.Upstreams.Vertex[i]
		ch.ProxyURL = sanitizeURLOrDSN(ch.ProxyURL)
		ch.ExpressAPIKey = maskSecret(ch.ExpressAPIKey)
		ch.CredentialsJSON = maskSecret(ch.CredentialsJSON)
		redactWebhooks(ch.Budget.Webhooks)
	}

	for i := range out.Tokens {
		out.Tokens[i].Key = maskSecret(out.Tokens[i].Key)
		redactWebhooks(out.Tokens[i].Budget.Webhooks)
	}

	return out, nil
}

func redactWebhooks(hooks []config.WebhookTarget) {
	for i := range hooks {
		hooks[i].URL = sanitizeURLOrDSN(hooks[i].URL)
	}
}

func isJSONNull(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null"))
}

func restoreSecret(incoming, existing, fieldName string) (string, error) {
	if incoming != RedactedSecret {
		return incoming, nil
	}
	if strings.TrimSpace(existing) == "" {
		return "", fmt.Errorf("%s cannot be set to the redacted sentinel", fieldName)
	}
	return existing, nil
}

func restoreSanitizedURL(incoming, existing, fieldName string) (string, error) {
	if incoming == RedactedSecret {
		if strings.TrimSpace(existing) == "" {
			return "", fmt.Errorf("%s cannot be set to the redacted sentinel", fieldName)
		}
		return existing, nil
	}
	if strings.TrimSpace(existing) != "" && incoming == sanitizeURLOrDSN(existing) {
		return existing, nil
	}
	return incoming, nil
}

// mergeConfigJSON merges a partial or full JSON config payload onto a clone of
// existing, preserving omitted top-level sections, omitted nested credential
// fields, and any secret/URL fields carrying RedactedSecret or their sanitized
// representation.
func mergeConfigJSON(existing *config.Config, rawBody []byte) (*config.Config, error) {
	var rawTop map[string]json.RawMessage
	if err := json.Unmarshal(rawBody, &rawTop); err != nil {
		return nil, fmt.Errorf("invalid JSON: %w", err)
	}
	if rawTop == nil {
		return nil, fmt.Errorf("invalid JSON: expected object")
	}

	merged, err := existing.Clone()
	if err != nil {
		return nil, err
	}

	if raw, ok := rawTop["server"]; ok && !isJSONNull(raw) {
		prevSecret := existing.Server.AdminSecret
		if err := json.Unmarshal(raw, &merged.Server); err != nil {
			return nil, fmt.Errorf("invalid server config: %w", err)
		}
		if strings.TrimSpace(merged.Server.AdminSecret) == "" || merged.Server.AdminSecret == RedactedSecret {
			merged.Server.AdminSecret = prevSecret
		}
	}

	if raw, ok := rawTop["storage"]; ok && !isJSONNull(raw) {
		prevDSN := existing.Storage.PostgresDSN
		prevRedis := existing.Storage.RedisURL
		if err := json.Unmarshal(raw, &merged.Storage); err != nil {
			return nil, fmt.Errorf("invalid storage config: %w", err)
		}
		if merged.Storage.PostgresDSN, err = restoreSanitizedURL(merged.Storage.PostgresDSN, prevDSN, "storage.postgres_dsn"); err != nil {
			return nil, err
		}
		if merged.Storage.RedisURL, err = restoreSanitizedURL(merged.Storage.RedisURL, prevRedis, "storage.redis_url"); err != nil {
			return nil, err
		}
	}

	if raw, ok := rawTop["telemetry"]; ok && !isJSONNull(raw) {
		if err := json.Unmarshal(raw, &merged.Telemetry); err != nil {
			return nil, fmt.Errorf("invalid telemetry config: %w", err)
		}
	}

	if raw, ok := rawTop["files"]; ok && !isJSONNull(raw) {
		if err := json.Unmarshal(raw, &merged.Files); err != nil {
			return nil, fmt.Errorf("invalid files config: %w", err)
		}
	}

	if raw, ok := rawTop["live"]; ok && !isJSONNull(raw) {
		if err := json.Unmarshal(raw, &merged.Live); err != nil {
			return nil, fmt.Errorf("invalid live config: %w", err)
		}
	}

	if raw, ok := rawTop["plugins"]; ok && !isJSONNull(raw) {
		if err := json.Unmarshal(raw, &merged.Plugins); err != nil {
			return nil, fmt.Errorf("invalid plugins config: %w", err)
		}
	}

	if raw, ok := rawTop["overrides"]; ok && !isJSONNull(raw) {
		if err := json.Unmarshal(raw, &merged.Overrides); err != nil {
			return nil, fmt.Errorf("invalid overrides config: %w", err)
		}
	}

	if raw, ok := rawTop["models"]; ok && !isJSONNull(raw) {
		var models []config.ModelConfig
		if err := json.Unmarshal(raw, &models); err != nil {
			return nil, fmt.Errorf("invalid models config: %w", err)
		}
		merged.Models = models
	}

	if raw, ok := rawTop["upstreams"]; ok && !isJSONNull(raw) {
		var rawUpstreams map[string]json.RawMessage
		if err := json.Unmarshal(raw, &rawUpstreams); err != nil {
			return nil, fmt.Errorf("invalid upstreams config: %w", err)
		}
		if rawAIS, ok := rawUpstreams["aistudio"]; ok && !isJSONNull(rawAIS) {
			ais, err := mergeAIStudioChannels(existing.Upstreams.AIStudio, rawAIS)
			if err != nil {
				return nil, err
			}
			merged.Upstreams.AIStudio = ais
		}
		if rawVTX, ok := rawUpstreams["vertex"]; ok && !isJSONNull(rawVTX) {
			vtx, err := mergeVertexChannels(existing.Upstreams.Vertex, rawVTX)
			if err != nil {
				return nil, err
			}
			merged.Upstreams.Vertex = vtx
		}
	}

	if raw, ok := rawTop["tokens"]; ok && !isJSONNull(raw) {
		toks, err := mergeTokens(existing.Tokens, raw)
		if err != nil {
			return nil, err
		}
		merged.Tokens = toks
	}

	return merged, nil
}

func mergeAIStudioChannels(existing []config.AIStudioChannel, raw json.RawMessage) ([]config.AIStudioChannel, error) {
	var rawItems []json.RawMessage
	if err := json.Unmarshal(raw, &rawItems); err != nil {
		return nil, fmt.Errorf("invalid upstreams.aistudio: %w", err)
	}
	existingByID := make(map[string]config.AIStudioChannel, len(existing))
	for _, ch := range existing {
		if ch.ID != "" {
			existingByID[ch.ID] = ch
		}
	}

	out := make([]config.AIStudioChannel, 0, len(rawItems))
	for idx, rawItem := range rawItems {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(rawItem, &fields); err != nil {
			return nil, fmt.Errorf("invalid upstreams.aistudio[%d]: %w", idx, err)
		}
		var idProbe struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(rawItem, &idProbe)

		prev, hasPrev := existingByID[idProbe.ID]
		prevKeys := append([]config.AIStudioKey(nil), prev.Keys...)
		prevWebhooks := append([]config.WebhookTarget(nil), prev.Budget.Webhooks...)
		var mergedCh config.AIStudioChannel
		if hasPrev {
			mergedCh = prev
			if _, hasKeys := fields["keys"]; hasKeys {
				mergedCh.Keys = nil
			}
			if hasBudgetWebhooks(fields) {
				mergedCh.Budget.Webhooks = nil
			}
		}
		if err := json.Unmarshal(rawItem, &mergedCh); err != nil {
			return nil, fmt.Errorf("invalid upstreams.aistudio[%d]: %w", idx, err)
		}

		var err error
		if mergedCh.BaseURL, err = restoreSanitizedURL(mergedCh.BaseURL, prev.BaseURL, fmt.Sprintf("upstreams.aistudio[%d].base_url", idx)); err != nil {
			return nil, err
		}
		if mergedCh.ProxyURL, err = restoreSanitizedURL(mergedCh.ProxyURL, prev.ProxyURL, fmt.Sprintf("upstreams.aistudio[%d].proxy_url", idx)); err != nil {
			return nil, err
		}

		if rawKeys, ok := fields["keys"]; ok && !isJSONNull(rawKeys) {
			mergedKeys, err := mergeAIStudioKeys(prevKeys, rawKeys, idx)
			if err != nil {
				return nil, err
			}
			mergedCh.Keys = mergedKeys
		}

		if hasBudgetWebhooks(fields) {
			if err := mergeWebhooks(mergedCh.Budget.Webhooks, prevWebhooks, fmt.Sprintf("upstreams.aistudio[%d].budget.webhooks", idx)); err != nil {
				return nil, err
			}
		}

		out = append(out, mergedCh)
	}
	return out, nil
}

func mergeAIStudioKeys(existing []config.AIStudioKey, raw json.RawMessage, chIdx int) ([]config.AIStudioKey, error) {
	var rawKeys []json.RawMessage
	if err := json.Unmarshal(raw, &rawKeys); err != nil {
		return nil, fmt.Errorf("invalid upstreams.aistudio[%d].keys: %w", chIdx, err)
	}
	existingByID := make(map[string]config.AIStudioKey, len(existing))
	for _, k := range existing {
		if k.ID != "" {
			existingByID[k.ID] = k
		}
	}

	out := make([]config.AIStudioKey, 0, len(rawKeys))
	for j, rawKey := range rawKeys {
		var idProbe struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(rawKey, &idProbe)

		var prev config.AIStudioKey
		hasPrev := false
		if idProbe.ID != "" {
			prev, hasPrev = existingByID[idProbe.ID]
		} else if j < len(existing) {
			prev = existing[j]
			hasPrev = true
		}

		var mergedKey config.AIStudioKey
		if hasPrev {
			mergedKey = prev
		}
		if err := json.Unmarshal(rawKey, &mergedKey); err != nil {
			return nil, fmt.Errorf("invalid upstreams.aistudio[%d].keys[%d]: %w", chIdx, j, err)
		}
		var err error
		if mergedKey.APIKey, err = restoreSecret(mergedKey.APIKey, prev.APIKey, fmt.Sprintf("upstreams.aistudio[%d].keys[%d].api_key", chIdx, j)); err != nil {
			return nil, err
		}
		out = append(out, mergedKey)
	}
	return out, nil
}

func mergeVertexChannels(existing []config.VertexChannel, raw json.RawMessage) ([]config.VertexChannel, error) {
	var rawItems []json.RawMessage
	if err := json.Unmarshal(raw, &rawItems); err != nil {
		return nil, fmt.Errorf("invalid upstreams.vertex: %w", err)
	}
	existingByID := make(map[string]config.VertexChannel, len(existing))
	for _, ch := range existing {
		if ch.ID != "" {
			existingByID[ch.ID] = ch
		}
	}

	out := make([]config.VertexChannel, 0, len(rawItems))
	for idx, rawItem := range rawItems {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(rawItem, &fields); err != nil {
			return nil, fmt.Errorf("invalid upstreams.vertex[%d]: %w", idx, err)
		}
		var idProbe struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(rawItem, &idProbe)

		prev, hasPrev := existingByID[idProbe.ID]
		prevWebhooks := append([]config.WebhookTarget(nil), prev.Budget.Webhooks...)
		var mergedCh config.VertexChannel
		if hasPrev {
			mergedCh = prev
			if hasBudgetWebhooks(fields) {
				mergedCh.Budget.Webhooks = nil
			}
		}
		if err := json.Unmarshal(rawItem, &mergedCh); err != nil {
			return nil, fmt.Errorf("invalid upstreams.vertex[%d]: %w", idx, err)
		}

		var err error
		if mergedCh.ProxyURL, err = restoreSanitizedURL(mergedCh.ProxyURL, prev.ProxyURL, fmt.Sprintf("upstreams.vertex[%d].proxy_url", idx)); err != nil {
			return nil, err
		}
		if mergedCh.ExpressAPIKey, err = restoreSecret(mergedCh.ExpressAPIKey, prev.ExpressAPIKey, fmt.Sprintf("upstreams.vertex[%d].express_api_key", idx)); err != nil {
			return nil, err
		}
		if mergedCh.CredentialsJSON, err = restoreSecret(mergedCh.CredentialsJSON, prev.CredentialsJSON, fmt.Sprintf("upstreams.vertex[%d].credentials_json", idx)); err != nil {
			return nil, err
		}
		if hasBudgetWebhooks(fields) {
			if err := mergeWebhooks(mergedCh.Budget.Webhooks, prevWebhooks, fmt.Sprintf("upstreams.vertex[%d].budget.webhooks", idx)); err != nil {
				return nil, err
			}
		}

		out = append(out, mergedCh)
	}
	return out, nil
}

func mergeTokens(existing []config.ClientToken, raw json.RawMessage) ([]config.ClientToken, error) {
	var rawItems []json.RawMessage
	if err := json.Unmarshal(raw, &rawItems); err != nil {
		return nil, fmt.Errorf("invalid tokens: %w", err)
	}
	existingByID := make(map[string]config.ClientToken, len(existing))
	for _, t := range existing {
		if t.ID != "" {
			existingByID[t.ID] = t
		}
	}

	out := make([]config.ClientToken, 0, len(rawItems))
	for idx, rawItem := range rawItems {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(rawItem, &fields); err != nil {
			return nil, fmt.Errorf("invalid tokens[%d]: %w", idx, err)
		}
		var idProbe struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(rawItem, &idProbe)

		prev, hasPrev := existingByID[idProbe.ID]
		prevWebhooks := append([]config.WebhookTarget(nil), prev.Budget.Webhooks...)
		var mergedTok config.ClientToken
		if hasPrev {
			mergedTok = prev
			if hasBudgetWebhooks(fields) {
				mergedTok.Budget.Webhooks = nil
			}
		}
		if err := json.Unmarshal(rawItem, &mergedTok); err != nil {
			return nil, fmt.Errorf("invalid tokens[%d]: %w", idx, err)
		}

		var err error
		if mergedTok.Key, err = restoreSecret(mergedTok.Key, prev.Key, fmt.Sprintf("tokens[%d].key", idx)); err != nil {
			return nil, err
		}
		if hasBudgetWebhooks(fields) {
			if err := mergeWebhooks(mergedTok.Budget.Webhooks, prevWebhooks, fmt.Sprintf("tokens[%d].budget.webhooks", idx)); err != nil {
				return nil, err
			}
		}

		out = append(out, mergedTok)
	}
	return out, nil
}

func hasBudgetWebhooks(fields map[string]json.RawMessage) bool {
	rawBudget, ok := fields["budget"]
	if !ok || isJSONNull(rawBudget) {
		return false
	}
	var budgetFields map[string]json.RawMessage
	if err := json.Unmarshal(rawBudget, &budgetFields); err != nil {
		return false
	}
	rawHooks, ok := budgetFields["webhooks"]
	return ok && !isJSONNull(rawHooks)
}

func mergeWebhooks(incoming, existing []config.WebhookTarget, fieldPrefix string) error {
	used := make([]bool, len(existing))
	for i := range incoming {
		urlVal := incoming[i].URL
		if urlVal == RedactedSecret {
			if i < len(existing) && !used[i] && strings.TrimSpace(existing[i].URL) != "" {
				incoming[i].URL = existing[i].URL
				used[i] = true
				continue
			}
			return fmt.Errorf("%s[%d].url cannot be set to the redacted sentinel", fieldPrefix, i)
		}
		if strings.TrimSpace(urlVal) == "" {
			continue
		}
		// Prefer same-index match when sanitized URL matches existing webhook.
		if i < len(existing) && !used[i] && urlVal == sanitizeURLOrDSN(existing[i].URL) {
			incoming[i].URL = existing[i].URL
			used[i] = true
			continue
		}
		// Otherwise search unused existing webhooks for a sanitized URL match (handles reorders).
		for j := range existing {
			if !used[j] && urlVal == sanitizeURLOrDSN(existing[j].URL) {
				incoming[i].URL = existing[j].URL
				used[j] = true
				break
			}
		}
	}
	return nil
}
