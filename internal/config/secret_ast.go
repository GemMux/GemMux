// Package config — secret reference resolution (${ENV_VAR} and file://),
// yaml.Node comment/placeholder-preserving AST patching, and content-hash
// deduplication to prevent fsnotify self-write reload loops.
package config

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

const maxSecretFileBytes = 64 << 10 // 64 KiB cap for file:// secret expansion

var envPlaceholderRe = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

// ResolveEnvOnly expands ${ENV_VAR} placeholders without reading local file:// paths.
// Used for non-secret URL fields such as AIStudio.BaseURL.
func ResolveEnvOnly(val string) string {
	if strings.TrimSpace(val) == "" {
		return val
	}
	return envPlaceholderRe.ReplaceAllStringFunc(val, func(m string) string {
		sub := envPlaceholderRe.FindStringSubmatch(m)
		if len(sub) == 2 {
			if v, ok := os.LookupEnv(sub[1]); ok {
				return v
			}
		}
		return m
	})
}

// ResolveSecretValue expands ${ENV_VAR} placeholders and bounded file:///path references
// (capped at 64 KiB, regular files only) into runtime plaintext without modifying the
// raw on-disk YAML template.
func ResolveSecretValue(val string) string {
	trimmed := strings.TrimSpace(val)
	if trimmed == "" {
		return val
	}
	if strings.HasPrefix(trimmed, "file://") {
		p := ResolveEnvOnly(strings.TrimPrefix(trimmed, "file://"))
		f, err := os.Open(p)
		if err != nil {
			return val
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil || info.IsDir() {
			return val
		}
		raw, err := io.ReadAll(io.LimitReader(f, maxSecretFileBytes+1))
		if err != nil || len(raw) > maxSecretFileBytes {
			return val
		}
		return strings.TrimSpace(string(raw))
	}
	return ResolveEnvOnly(val)
}

// isSecretRef returns true when s contains ${ENV_VAR} or a file:// secret reference.
func isSecretRef(s string) bool {
	return strings.HasPrefix(strings.TrimSpace(s), "file://") || envPlaceholderRe.MatchString(s)
}

// expandSecrets resolves ${ENV_VAR} and file:// across all secret/network fields in-place.
func (c *Config) expandSecrets() {
	c.Server.AdminSecret = ResolveSecretValue(c.Server.AdminSecret)
	c.Storage.PostgresDSN = ResolveSecretValue(c.Storage.PostgresDSN)
	c.Storage.RedisURL = ResolveSecretValue(c.Storage.RedisURL)
	for i := range c.Upstreams.AIStudio {
		ch := &c.Upstreams.AIStudio[i]
		ch.BaseURL = ResolveEnvOnly(ch.BaseURL)
		ch.ProxyURL = ResolveSecretValue(ch.ProxyURL)
		for j := range ch.Keys {
			ch.Keys[j].APIKey = ResolveSecretValue(ch.Keys[j].APIKey)
		}
		for j := range ch.Budget.Webhooks {
			ch.Budget.Webhooks[j].URL = ResolveSecretValue(ch.Budget.Webhooks[j].URL)
		}
	}
	for i := range c.Upstreams.Vertex {
		ch := &c.Upstreams.Vertex[i]
		ch.ProxyURL = ResolveSecretValue(ch.ProxyURL)
		ch.ExpressAPIKey = ResolveSecretValue(ch.ExpressAPIKey)
		ch.CredentialsFile = ResolveSecretValue(ch.CredentialsFile)
		ch.CredentialsJSON = ResolveSecretValue(ch.CredentialsJSON)
		for j := range ch.Budget.Webhooks {
			ch.Budget.Webhooks[j].URL = ResolveSecretValue(ch.Budget.Webhooks[j].URL)
		}
	}
	for i := range c.Tokens {
		c.Tokens[i].Key = ResolveSecretValue(c.Tokens[i].Key)
		for j := range c.Tokens[i].Budget.Webhooks {
			c.Tokens[i].Budget.Webhooks[j].URL = ResolveSecretValue(c.Tokens[i].Budget.Webhooks[j].URL)
		}
	}
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// mergePreservingYAMLNode updates an existing YAML document's AST in-place from
// nextCfg so top-level/field comments and unresolved ${ENV_VAR} / file:// secret
// placeholders remain intact across WebUI/API writes.
func mergePreservingYAMLNode(existingRaw []byte, nextCfg *Config) ([]byte, error) {
	nextRaw, err := yaml.Marshal(nextCfg)
	if err != nil {
		return nil, err
	}
	if len(strings.TrimSpace(string(existingRaw))) == 0 {
		return nextRaw, nil
	}

	var dstDoc, srcDoc yaml.Node
	if err := yaml.Unmarshal(existingRaw, &dstDoc); err != nil {
		return nextRaw, nil
	}
	if err := yaml.Unmarshal(nextRaw, &srcDoc); err != nil {
		return nextRaw, nil
	}
	if dstDoc.Kind != yaml.DocumentNode || len(dstDoc.Content) == 0 ||
		srcDoc.Kind != yaml.DocumentNode || len(srcDoc.Content) == 0 {
		return nextRaw, nil
	}

	mergeNode(dstDoc.Content[0], srcDoc.Content[0])

	var out strings.Builder
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(2)
	if err := enc.Encode(&dstDoc); err != nil {
		return nextRaw, nil
	}
	_ = enc.Close()
	return []byte(out.String()), nil
}

// mergeNode recursively merges src into dst while preserving dst's YAML comments
// and retaining ${ENV_VAR}/file:// placeholders whenever src carries the resolved value.
func mergeNode(dst, src *yaml.Node) {
	if dst == nil || src == nil {
		return
	}
	if dst.Kind == yaml.MappingNode && src.Kind == yaml.MappingNode {
		dstIdx := make(map[string]int, len(dst.Content)/2)
		for i := 0; i+1 < len(dst.Content); i += 2 {
			dstIdx[dst.Content[i].Value] = i
		}
		srcKeys := make(map[string]bool, len(src.Content)/2)
		for i := 0; i+1 < len(src.Content); i += 2 {
			k := src.Content[i].Value
			srcKeys[k] = true
			srcVal := src.Content[i+1]
			if pos, exists := dstIdx[k]; exists {
				mergeNode(dst.Content[pos+1], srcVal)
			} else {
				dst.Content = append(dst.Content, src.Content[i], srcVal)
			}
		}
		// Remove keys deleted from src.
		filtered := make([]*yaml.Node, 0, len(dst.Content))
		for i := 0; i+1 < len(dst.Content); i += 2 {
			if srcKeys[dst.Content[i].Value] {
				filtered = append(filtered, dst.Content[i], dst.Content[i+1])
			}
		}
		dst.Content = filtered
		return
	}

	if dst.Kind == yaml.SequenceNode && src.Kind == yaml.SequenceNode {
		mergeSequenceNode(dst, src)
		return
	}

	if dst.Kind == yaml.ScalarNode && src.Kind == yaml.ScalarNode {
		// If dst holds a ${ENV_VAR} or file:// placeholder whose resolved value
		// equals src.Value, preserve the secret placeholder intact!
		if isSecretRef(dst.Value) && ResolveSecretValue(dst.Value) == src.Value {
			return
		}
		dst.Tag = src.Tag
		dst.Value = src.Value
		return
	}

	// Kind changed — replace content while keeping dst's leading/line comments.
	head, line, foot := dst.HeadComment, dst.LineComment, dst.FootComment
	*dst = *src
	dst.HeadComment, dst.LineComment, dst.FootComment = head, line, foot
}

var secretIdentityFields = []string{
	"url",
	"key",
	"api_key",
	"express_api_key",
	"credentials_file",
	"credentials_json",
}

// mergeSequenceNode builds a merged sequence in src order while matching each src
// item to at most one unused dst item so comments and secret placeholders survive
// additions, deletions, and reorders.
func mergeSequenceNode(dst, src *yaml.Node) {
	matchedDst := make([]int, len(src.Content))
	for i := range matchedDst {
		matchedDst[i] = -1
	}
	usedDst := make([]bool, len(dst.Content))

	// Pass 1: match mapping items by non-empty "id".
	for i, srcItem := range src.Content {
		if srcItem.Kind != yaml.MappingNode {
			continue
		}
		srcID := strings.TrimSpace(mappingScalarValue(srcItem, "id"))
		if srcID == "" {
			continue
		}
		for j, dstItem := range dst.Content {
			if usedDst[j] || dstItem.Kind != yaml.MappingNode {
				continue
			}
			if strings.TrimSpace(mappingScalarValue(dstItem, "id")) == srcID {
				matchedDst[i] = j
				usedDst[j] = true
				break
			}
		}
	}

	// Pass 2: match remaining mapping items by non-empty "name".
	for i, srcItem := range src.Content {
		if matchedDst[i] >= 0 || srcItem.Kind != yaml.MappingNode {
			continue
		}
		srcName := strings.TrimSpace(mappingScalarValue(srcItem, "name"))
		if srcName == "" {
			continue
		}
		for j, dstItem := range dst.Content {
			if usedDst[j] || dstItem.Kind != yaml.MappingNode {
				continue
			}
			if strings.TrimSpace(mappingScalarValue(dstItem, "name")) == srcName {
				matchedDst[i] = j
				usedDst[j] = true
				break
			}
		}
	}

	// Pass 3: match remaining keyless mapping items (e.g. webhooks, unnamed keys)
	// by comparing secret fields via ResolveSecretValue.
	for i, srcItem := range src.Content {
		if matchedDst[i] >= 0 || srcItem.Kind != yaml.MappingNode {
			continue
		}
		for j, dstItem := range dst.Content {
			if usedDst[j] || dstItem.Kind != yaml.MappingNode {
				continue
			}
			if matchesSecretField(dstItem, srcItem) {
				matchedDst[i] = j
				usedDst[j] = true
				break
			}
		}
	}

	// Pass 4: match scalar sequence items by literal or resolved secret value.
	for i, srcItem := range src.Content {
		if matchedDst[i] >= 0 || srcItem.Kind != yaml.ScalarNode {
			continue
		}
		for j, dstItem := range dst.Content {
			if usedDst[j] || dstItem.Kind != yaml.ScalarNode {
				continue
			}
			if dstItem.Value == srcItem.Value ||
				(isSecretRef(dstItem.Value) && ResolveSecretValue(dstItem.Value) == srcItem.Value) {
				matchedDst[i] = j
				usedDst[j] = true
				break
			}
		}
	}

	merged := make([]*yaml.Node, 0, len(src.Content))
	for i, srcItem := range src.Content {
		if j := matchedDst[i]; j >= 0 {
			dstItem := dst.Content[j]
			mergeNode(dstItem, srcItem)
			merged = append(merged, dstItem)
		} else {
			merged = append(merged, srcItem)
		}
	}
	dst.Content = merged
}

func mappingScalarValue(n *yaml.Node, key string) string {
	if n == nil || n.Kind != yaml.MappingNode {
		return ""
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == key && n.Content[i+1].Kind == yaml.ScalarNode {
			return n.Content[i+1].Value
		}
	}
	return ""
}

func matchesSecretField(dstItem, srcItem *yaml.Node) bool {
	for _, field := range secretIdentityFields {
		dstVal := mappingScalarValue(dstItem, field)
		srcVal := mappingScalarValue(srcItem, field)
		if strings.TrimSpace(dstVal) == "" || strings.TrimSpace(srcVal) == "" {
			continue
		}
		if dstVal == srcVal || ResolveSecretValue(dstVal) == srcVal {
			return true
		}
	}
	return false
}
