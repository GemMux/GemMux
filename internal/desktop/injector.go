// Package desktop provides local AI coding tool configuration discovery,
// 1-click GemMux injection, and atomic pre-change backup/restore for:
//   - Claude Code (~/.claude/settings.json)
//   - OpenAI Codex CLI (~/.codex/config.toml)
//   - Gemini API CLI (~/.config/gemini-api/config.yaml)
package desktop

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

const (
	codexBeginMarker = "# BEGIN GEMMUX MANAGED"
	codexEndMarker   = "# END GEMMUX MANAGED"
)

// ClientToolStatus describes a local AI coding client's config & backup state.
type ClientToolStatus struct {
	ID              string `json:"id"` // claude-code | codex | gemini-api
	Name            string `json:"name"`
	ConfigPath      string `json:"config_path"`
	Exists          bool   `json:"exists"`
	Injected        bool   `json:"injected"`
	BackupAvailable bool   `json:"backup_available"`
	BackupPath      string `json:"backup_path,omitempty"`
}

// Injector manages atomic local CLI tool config injection and backup restoration.
type Injector struct {
	homeDir   string
	backupDir string
}

// NewInjector creates an Injector rooted at the user's home directory (or custom dir for tests).
func NewInjector(homeDir string) (*Injector, error) {
	if strings.TrimSpace(homeDir) == "" {
		h, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		homeDir = h
	}
	return &Injector{
		homeDir:   homeDir,
		backupDir: filepath.Join(homeDir, ".gemmux", "backups"),
	}, nil
}

func (inj *Injector) toolPath(id string) (name, cfgPath, backupPath string, err error) {
	switch id {
	case "claude-code":
		return "Claude Code",
			filepath.Join(inj.homeDir, ".claude", "settings.json"),
			filepath.Join(inj.backupDir, "claude-code.orig.bak"),
			nil
	case "codex":
		return "OpenAI Codex CLI",
			filepath.Join(inj.homeDir, ".codex", "config.toml"),
			filepath.Join(inj.backupDir, "codex.orig.bak"),
			nil
	case "gemini-api":
		return "Gemini API CLI",
			filepath.Join(inj.homeDir, ".config", "gemini-api", "config.yaml"),
			filepath.Join(inj.backupDir, "gemini-api.orig.bak"),
			nil
	default:
		return "", "", "", fmt.Errorf("unsupported client tool %q", id)
	}
}

// ListClients inspects all supported local AI coding tools.
func (inj *Injector) ListClients() []ClientToolStatus {
	ids := []string{"claude-code", "codex", "gemini-api"}
	out := make([]ClientToolStatus, 0, len(ids))
	for _, id := range ids {
		name, cfgPath, bakPath, _ := inj.toolPath(id)
		st := ClientToolStatus{
			ID:         id,
			Name:       name,
			ConfigPath: cfgPath,
		}
		if err := rejectSymlink(cfgPath); err == nil {
			if raw, err := os.ReadFile(cfgPath); err == nil {
				st.Exists = true
				st.Injected = isInjected(id, raw)
			}
		}
		if err := rejectSymlink(bakPath); err == nil {
			if _, err := os.Lstat(bakPath); err == nil {
				st.BackupAvailable = true
				st.BackupPath = bakPath
			}
		}
		out = append(out, st)
	}
	return out
}

func isInjected(id string, raw []byte) bool {
	s := string(raw)
	switch id {
	case "claude-code":
		return strings.Contains(s, "ANTHROPIC_BASE_URL") && strings.Contains(s, "gm-sk-")
	case "codex":
		return strings.Contains(s, codexBeginMarker)
	case "gemini-api":
		return strings.Contains(s, "server_url:") && strings.Contains(s, "gm-sk-")
	}
	return false
}

// Inject backs up the original tool config (if not yet backed up) and atomically writes GemMux settings.
func (inj *Injector) Inject(toolID, baseURL, apiKey string) (ClientToolStatus, error) {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		baseURL = "http://127.0.0.1:8080"
	}
	if err := validateInjectBaseURL(baseURL); err != nil {
		return ClientToolStatus{}, err
	}
	apiKey = strings.TrimSpace(apiKey)
	if apiKey == "" {
		return ClientToolStatus{}, fmt.Errorf("api_key is required")
	}
	if containsControlChars(apiKey) {
		return ClientToolStatus{}, fmt.Errorf("api_key contains invalid control characters")
	}

	_, cfgPath, bakPath, err := inj.toolPath(toolID)
	if err != nil {
		return ClientToolStatus{}, err
	}
	if err := rejectSymlink(filepath.Dir(cfgPath)); err != nil {
		return ClientToolStatus{}, err
	}
	if err := rejectSymlink(cfgPath); err != nil {
		return ClientToolStatus{}, err
	}
	if err := rejectSymlink(inj.backupDir); err != nil {
		return ClientToolStatus{}, err
	}
	if err := rejectSymlink(bakPath); err != nil {
		return ClientToolStatus{}, err
	}

	if err := inj.ensureBackup(cfgPath, bakPath); err != nil {
		return ClientToolStatus{}, err
	}

	var updated []byte
	switch toolID {
	case "claude-code":
		updated, err = buildClaudeCodeConfig(cfgPath, baseURL, apiKey)
	case "codex":
		updated, err = buildCodexConfig(cfgPath, baseURL, apiKey)
	case "gemini-api":
		updated, err = buildGeminiAPIConfig(cfgPath, baseURL, apiKey)
	}
	if err != nil {
		return ClientToolStatus{}, err
	}
	if err := atomicWriteFile(cfgPath, updated, 0o600); err != nil {
		return ClientToolStatus{}, err
	}

	for _, st := range inj.ListClients() {
		if st.ID == toolID {
			return st, nil
		}
	}
	return ClientToolStatus{}, nil
}

// Restore atomically reverts a tool's config file to its pre-GemMux backup snapshot.
func (inj *Injector) Restore(toolID string) (ClientToolStatus, error) {
	_, cfgPath, bakPath, err := inj.toolPath(toolID)
	if err != nil {
		return ClientToolStatus{}, err
	}
	if err := rejectSymlink(filepath.Dir(cfgPath)); err != nil {
		return ClientToolStatus{}, err
	}
	if err := rejectSymlink(cfgPath); err != nil {
		return ClientToolStatus{}, err
	}
	if err := rejectSymlink(inj.backupDir); err != nil {
		return ClientToolStatus{}, err
	}
	if err := rejectSymlink(bakPath); err != nil {
		return ClientToolStatus{}, err
	}
	raw, err := os.ReadFile(bakPath)
	if err != nil {
		if os.IsNotExist(err) {
			return ClientToolStatus{}, fmt.Errorf("no backup found for %s", toolID)
		}
		return ClientToolStatus{}, err
	}
	if string(raw) == "__GEMMUX_FILE_DID_NOT_EXIST__" {
		_ = os.Remove(cfgPath)
	} else {
		if err := atomicWriteFile(cfgPath, raw, 0o600); err != nil {
			return ClientToolStatus{}, err
		}
	}
	_ = os.Remove(bakPath)

	for _, st := range inj.ListClients() {
		if st.ID == toolID {
			return st, nil
		}
	}
	return ClientToolStatus{}, nil
}

func (inj *Injector) ensureBackup(cfgPath, bakPath string) error {
	if err := os.MkdirAll(inj.backupDir, 0o700); err != nil {
		return err
	}
	// Preserve the original pristine backup so repeated Inject calls never overwrite it.
	if _, err := os.Stat(bakPath); err == nil {
		return nil
	}
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		if os.IsNotExist(err) {
			return atomicWriteFile(bakPath, []byte("__GEMMUX_FILE_DID_NOT_EXIST__"), 0o600)
		}
		return err
	}
	// Also save a timestamped archive copy.
	tsPath := fmt.Sprintf("%s.%s", bakPath, time.Now().UTC().Format("20060102-150405"))
	_ = atomicWriteFile(tsPath, raw, 0o600)
	return atomicWriteFile(bakPath, raw, 0o600)
}

func buildClaudeCodeConfig(cfgPath, baseURL, apiKey string) ([]byte, error) {
	doc := make(map[string]any)
	if raw, err := os.ReadFile(cfgPath); err == nil && len(strings.TrimSpace(string(raw))) > 0 {
		if err := json.Unmarshal(raw, &doc); err != nil {
			return nil, fmt.Errorf("parse existing claude settings.json: %w", err)
		}
	}
	envMap, ok := doc["env"].(map[string]any)
	if !ok || envMap == nil {
		envMap = make(map[string]any)
	}
	envMap["ANTHROPIC_BASE_URL"] = baseURL
	envMap["ANTHROPIC_AUTH_TOKEN"] = apiKey
	doc["env"] = envMap
	return json.MarshalIndent(doc, "", "  ")
}

func buildCodexConfig(cfgPath, baseURL, apiKey string) ([]byte, error) {
	existing := ""
	if raw, err := os.ReadFile(cfgPath); err == nil {
		existing = string(raw)
	}
	// Strip prior managed block if re-injecting.
	if start := strings.Index(existing, codexBeginMarker); start >= 0 {
		if end := strings.Index(existing[start:], codexEndMarker); end >= 0 {
			existing = strings.TrimSpace(existing[:start] + existing[start+end+len(codexEndMarker):])
		}
	}

	block := fmt.Sprintf(`%s
model_provider = "gemmux"

[model_providers.gemmux]
name = "GemMux"
base_url = %s
wire_api = "responses"
experimental_bearer_token = %s
%s
`, codexBeginMarker, tomlQuoteBasicString(baseURL+"/v1"), tomlQuoteBasicString(apiKey), codexEndMarker)

	if strings.TrimSpace(existing) == "" {
		return []byte(block), nil
	}
	return []byte(strings.TrimSpace(existing) + "\n\n" + block), nil
}

func buildGeminiAPIConfig(cfgPath, baseURL, apiKey string) ([]byte, error) {
	doc := make(map[string]any)
	if raw, err := os.ReadFile(cfgPath); err == nil && len(strings.TrimSpace(string(raw))) > 0 {
		if err := yaml.Unmarshal(raw, &doc); err != nil {
			return nil, fmt.Errorf("parse existing gemini-api config.yaml: %w", err)
		}
	}
	doc["server_url"] = baseURL
	doc["api_key"] = apiKey
	return yaml.Marshal(doc)
}

func atomicWriteFile(path string, content []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := rejectSymlink(dir); err != nil {
		return err
	}
	if err := rejectSymlink(path); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".gemmux-inject-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(content); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Chmod(tmpPath, perm); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return os.Rename(tmpPath, path)
}

func validateInjectBaseURL(raw string) error {
	if containsControlChars(raw) {
		return fmt.Errorf("base_url contains invalid control characters")
	}
	u, err := url.Parse(raw)
	if err != nil || u == nil || u.Host == "" {
		return fmt.Errorf("invalid base_url %q", raw)
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		return nil
	default:
		return fmt.Errorf("base_url scheme must be http or https")
	}
}

func containsControlChars(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

// tomlQuoteBasicString encodes s as a TOML basic string ("..."), escaping backslashes,
// quotes, and control characters so untrusted values cannot break out into new keys/tables.
func tomlQuoteBasicString(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 2)
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\b':
			b.WriteString(`\b`)
		case '\t':
			b.WriteString(`\t`)
		case '\n':
			b.WriteString(`\n`)
		case '\f':
			b.WriteString(`\f`)
		case '\r':
			b.WriteString(`\r`)
		default:
			if r < 0x20 || r == 0x7f {
				fmt.Fprintf(&b, `\u%04x`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

func rejectSymlink(path string) error {
	fi, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing to access symlink path %q", path)
	}
	return nil
}
