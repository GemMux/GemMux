// Package config — secret reference resolution (${ENV_VAR} and file://),
// yaml.Node comment/placeholder-preserving AST patching, and content-hash
// deduplication to prevent fsnotify self-write reload loops.
package config

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

var envPlaceholderRe = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

// ResolveSecretValue expands ${ENV_VAR} placeholders and file:///path references
// into runtime plaintext without modifying the raw on-disk YAML template.
func ResolveSecretValue(val string) string {
	trimmed := strings.TrimSpace(val)
	if trimmed == "" {
		return val
	}
	if strings.HasPrefix(trimmed, "file://") {
		p := strings.TrimPrefix(trimmed, "file://")
		p = envPlaceholderRe.ReplaceAllStringFunc(p, func(m string) string {
			sub := envPlaceholderRe.FindStringSubmatch(m)
			if len(sub) == 2 {
				if v, ok := os.LookupEnv(sub[1]); ok {
					return v
				}
			}
			return m
		})
		if raw, err := os.ReadFile(p); err == nil {
			return strings.TrimSpace(string(raw))
		}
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
		ch.BaseURL = ResolveSecretValue(ch.BaseURL)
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
		// Preserve per-element comments & placeholders when sequence length aligns by index or id/key.
		if len(dst.Content) == len(src.Content) {
			for i := range dst.Content {
				mergeNode(dst.Content[i], src.Content[i])
			}
			return
		}
		dst.Content = src.Content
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
