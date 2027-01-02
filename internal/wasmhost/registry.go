// Package wasmhost — Community .wasm plugin registry index fetcher and
// strict SHA-256 verified 1-click installer, toggler, and uninstaller.
package wasmhost

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/gemmux/gemmux/internal/config"
	"github.com/gemmux/gemmux/internal/upstream/proxy"
)

func (m *Manager) registryHTTPClient(timeout time.Duration) *http.Client {
	if m.registryClientFactory != nil {
		return m.registryClientFactory(timeout)
	}
	return newRegistryHTTPClient(timeout)
}

// SetRegistryClientFactory overrides the HTTP client factory used for registry fetches and downloads (for tests).
func (m *Manager) SetRegistryClientFactory(fn func(timeout time.Duration) *http.Client) {
	m.registryClientFactory = fn
}

func newRegistryHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			DialContext:         proxy.DialSafePublicContext(&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}),
			TLSHandshakeTimeout: 10 * time.Second,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("too many redirects")
			}
			if !strings.EqualFold(req.URL.Scheme, "https") || req.URL.User != nil {
				return errors.New("redirect to non-HTTPS URL blocked")
			}
			return nil
		},
	}
}

const maxPluginDownloadBytes = 32 << 20 // 32 MiB hard safety cap

var validPluginIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
var validHostLabelRe = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)

// sanitizeAllowedHosts trims, lowercases, deduplicates, and validates outbound HTTP hostnames.
// Wildcards, schemes, paths, ports, userinfo, and SSRF-blocked IP literals are strictly rejected.
func sanitizeAllowedHosts(hosts []string) ([]string, error) {
	seen := make(map[string]bool, len(hosts))
	out := make([]string, 0, len(hosts))
	for _, raw := range hosts {
		h := strings.ToLower(strings.TrimSpace(raw))
		if h == "" {
			continue
		}
		if err := validateAllowedHost(h); err != nil {
			return nil, err
		}
		if !seen[h] {
			seen[h] = true
			out = append(out, h)
		}
	}
	return out, nil
}

func validateAllowedHost(host string) error {
	if len(host) > 253 {
		return fmt.Errorf("invalid allowed_host %q: hostname too long", host)
	}
	if strings.ContainsAny(host, "* \t\r\n/\\:@?#") {
		return fmt.Errorf("invalid allowed_host %q: must be a bare hostname without wildcards, scheme, path, or port", host)
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return fmt.Errorf("invalid allowed_host %q: loopback hostnames are not allowed", host)
	}
	if ip := net.ParseIP(host); ip != nil {
		if proxy.IsBlockedSSRFIP(ip) {
			return fmt.Errorf("invalid allowed_host %q: private/loopback IP addresses are not allowed", host)
		}
		return nil
	}
	if strings.HasPrefix(host, ".") || strings.HasSuffix(host, ".") || strings.Contains(host, "..") {
		return fmt.Errorf("invalid allowed_host %q: malformed hostname", host)
	}
	labels := strings.Split(host, ".")
	for _, label := range labels {
		if !validHostLabelRe.MatchString(label) {
			return fmt.Errorf("invalid allowed_host %q: invalid DNS label %q", host, label)
		}
	}
	return nil
}

func annotateRegistryPlugins(entries []RegistryPluginEntry, snapshot []PluginStatus) []RegistryPluginEntry {
	installedByID := make(map[string]string, len(snapshot)*2)
	for _, st := range snapshot {
		key := strings.TrimSuffix(filepath.Base(st.File), ".wasm")
		installedByID[strings.ToLower(key)] = strings.ToLower(st.SHA256)
		installedByID[strings.ToLower(st.Name)] = strings.ToLower(st.SHA256)
	}
	out := make([]RegistryPluginEntry, len(entries))
	for i, src := range entries {
		p := src
		p.Installed = false
		p.UpdateAvailable = false
		if len(src.Hooks) > 0 {
			p.Hooks = append([]string(nil), src.Hooks...)
		}
		if len(src.AllowedHosts) > 0 {
			p.AllowedHosts = append([]string(nil), src.AllowedHosts...)
		}
		if localSum, ok := installedByID[strings.ToLower(p.ID)]; ok {
			p.Installed = true
			if p.SHA256 != "" && localSum != "" && !strings.EqualFold(localSum, p.SHA256) {
				p.UpdateAvailable = true
			}
		}
		out[i] = p
	}
	return out
}

// CachedRegistryPlugins returns a freshly annotated copy of the last fetched registry index
// against the current installed plugin snapshot, or nil if the registry has not been fetched yet.
func (m *Manager) CachedRegistryPlugins() []RegistryPluginEntry {
	m.registryMu.RLock()
	cached := m.cachedRegistry
	if cached == nil {
		m.registryMu.RUnlock()
		return nil
	}
	entries := append([]RegistryPluginEntry(nil), cached.Plugins...)
	m.registryMu.RUnlock()
	return annotateRegistryPlugins(entries, m.Snapshot())
}

// RegistryIndex matches GemMux/gemmux-plugins index.json schema v1.
type RegistryIndex struct {
	SchemaVersion int                   `json:"schema_version"`
	GeneratedAt   string                `json:"generated_at"`
	Plugins       []RegistryPluginEntry `json:"plugins"`
}

// RegistryPluginEntry describes a downloadable community .wasm plugin.
type RegistryPluginEntry struct {
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	Version         string   `json:"version"`
	Description     string   `json:"description"`
	Author          string   `json:"author,omitempty"`
	License         string   `json:"license,omitempty"`
	MinCore         string   `json:"min_core,omitempty"`
	Hooks           []string `json:"hooks"`
	AllowHTTP       bool     `json:"allow_http"`
	AllowedHosts    []string `json:"allowed_hosts,omitempty"`
	Homepage        string   `json:"homepage,omitempty"`
	Repository      string   `json:"repository,omitempty"`
	WASMURL         string   `json:"wasm_url"`
	SHA256          string   `json:"sha256"`
	SizeBytes       int64    `json:"size_bytes,omitempty"`
	Installed       bool     `json:"installed"`
	UpdateAvailable bool     `json:"update_available"`
}

// InstallRequest specifies the plugin artifact and mandatory SHA-256 checksum to install.
type InstallRequest struct {
	ID           string         `json:"id"`
	Name         string         `json:"name,omitempty"`
	WASMURL      string         `json:"wasm_url"`
	SHA256       string         `json:"sha256"`
	Hooks        []string       `json:"hooks,omitempty"`
	AllowHTTP    bool           `json:"allow_http,omitempty"`
	AllowedHosts []string       `json:"allowed_hosts,omitempty"`
	Config       map[string]any `json:"config,omitempty"`
}

// FetchRegistry downloads and annotates the remote plugin registry index with local install state.
func (m *Manager) FetchRegistry(ctx context.Context, overrideURL string) (*RegistryIndex, error) {
	regURL := strings.TrimSpace(overrideURL)
	if regURL == "" {
		regURL = strings.TrimSpace(m.cfgMgr.Get().Plugins.RegistryURL)
	}
	if regURL == "" {
		return nil, errors.New("plugins.registry_url is empty")
	}
	u, err := url.Parse(regURL)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.User != nil {
		return nil, fmt.Errorf("invalid registry URL %q (HTTPS required)", regURL)
	}

	reqCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, regURL, nil)
	if err != nil {
		return nil, err
	}
	client := m.registryHTTPClient(15 * time.Second)
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch plugin registry: %s", proxy.SanitizeError(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("plugin registry HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	var idx RegistryIndex
	if err := json.Unmarshal(raw, &idx); err != nil {
		return nil, fmt.Errorf("parse registry index: %w", err)
	}

	cachedCopy := &RegistryIndex{
		SchemaVersion: idx.SchemaVersion,
		GeneratedAt:   idx.GeneratedAt,
		Plugins:       annotateRegistryPlugins(idx.Plugins, nil),
	}
	m.registryMu.Lock()
	m.cachedRegistry = cachedCopy
	m.registryMu.Unlock()

	idx.Plugins = annotateRegistryPlugins(cachedCopy.Plugins, m.Snapshot())
	return &idx, nil
}

// InstallFromRegistry downloads a .wasm binary, strictly verifies its SHA-256 digest,
// writes <id>.wasm and sidecar <id>.json atomically into plugins.dir, and hot-reloads.
func (m *Manager) InstallFromRegistry(ctx context.Context, req InstallRequest) (PluginStatus, error) {
	id := strings.ToLower(strings.TrimSpace(req.ID))
	if !validPluginIDRe.MatchString(id) {
		return PluginStatus{}, fmt.Errorf("invalid plugin id %q (must match ^[a-z0-9][a-z0-9_-]{0,63}$)", req.ID)
	}
	expectedSHA := strings.ToLower(strings.TrimSpace(req.SHA256))
	if len(expectedSHA) != 64 {
		return PluginStatus{}, errors.New("sha256 checksum (64 hex chars) is required for installation")
	}
	u, err := url.Parse(strings.TrimSpace(req.WASMURL))
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.User != nil {
		return PluginStatus{}, fmt.Errorf("invalid wasm_url %q (HTTPS required)", req.WASMURL)
	}

	allowHTTP := req.AllowHTTP
	var allowedHosts []string
	if allowHTTP {
		allowedHosts, err = sanitizeAllowedHosts(req.AllowedHosts)
		if err != nil {
			return PluginStatus{}, err
		}
	}

	dlCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	httpReq, err := http.NewRequestWithContext(dlCtx, http.MethodGet, req.WASMURL, nil)
	if err != nil {
		return PluginStatus{}, err
	}
	client := m.registryHTTPClient(45 * time.Second)
	resp, err := client.Do(httpReq)
	if err != nil {
		return PluginStatus{}, fmt.Errorf("download wasm: %s", proxy.SanitizeError(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return PluginStatus{}, fmt.Errorf("download wasm HTTP %d", resp.StatusCode)
	}
	wasmBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxPluginDownloadBytes+1))
	if err != nil {
		return PluginStatus{}, err
	}
	if len(wasmBytes) > maxPluginDownloadBytes {
		return PluginStatus{}, fmt.Errorf("wasm artifact exceeds %d byte cap", maxPluginDownloadBytes)
	}

	sum := sha256.Sum256(wasmBytes)
	actualSHA := hex.EncodeToString(sum[:])
	if !strings.EqualFold(actualSHA, expectedSHA) {
		return PluginStatus{}, fmt.Errorf("sha256 verification failed: expected %s, got %s", expectedSHA, actualSHA)
	}

	dir := m.cfgMgr.Get().Plugins.Dir
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return PluginStatus{}, err
	}

	hooks := normalizeHooks(req.Hooks)
	if len(hooks) == 0 {
		hooks = []string{"request_json"}
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = id
	}
	sidecar := config.WASMPluginEntry{
		Name:         name,
		File:         id + ".wasm",
		Enabled:      true,
		SHA256:       actualSHA,
		Hooks:        hooks,
		AllowHTTP:    allowHTTP,
		AllowedHosts: allowedHosts,
		Config:       req.Config,
	}
	sidecarJSON, err := json.MarshalIndent(sidecar, "", "  ")
	if err != nil {
		return PluginStatus{}, err
	}

	if err := atomicWriteFile(filepath.Join(dir, id+".wasm"), wasmBytes, 0o644); err != nil {
		return PluginStatus{}, err
	}
	if err := atomicWriteFile(filepath.Join(dir, id+".json"), append(sidecarJSON, '\n'), 0o644); err != nil {
		return PluginStatus{}, err
	}
	// Persist admin-approved HTTP privileges into config.yaml so Reload trusts
	// outbound host allowlists only from authoritative configuration. If HTTP was
	// disabled on reinstall/update, also update any existing config.yaml entry.
	_ = m.cfgMgr.Update(func(c *config.Config) error {
		for i := range c.Plugins.Entries {
			if filepath.Base(c.Plugins.Entries[i].File) == id+".wasm" {
				c.Plugins.Entries[i] = sidecar
				return nil
			}
		}
		if allowHTTP {
			c.Plugins.Entries = append(c.Plugins.Entries, sidecar)
		}
		return nil
	})
	if err := m.Reload(ctx); err != nil {
		return PluginStatus{}, err
	}

	for _, st := range m.Snapshot() {
		if st.File == id+".wasm" || strings.EqualFold(st.Name, name) {
			return st, nil
		}
	}
	return PluginStatus{Name: name, File: id + ".wasm", SHA256: actualSHA, Enabled: true, Hooks: hooks}, nil
}

// SetEnabled toggles a locally installed plugin's enabled flag in its sidecar manifest and reloads.
func (m *Manager) SetEnabled(ctx context.Context, pluginID string, enabled bool) error {
	id := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(pluginID), ".wasm"))
	if !validPluginIDRe.MatchString(id) {
		return fmt.Errorf("invalid plugin id %q", pluginID)
	}
	dir := m.cfgMgr.Get().Plugins.Dir
	wasmPath := filepath.Join(dir, id+".wasm")
	if _, err := os.Stat(wasmPath); err != nil {
		return fmt.Errorf("plugin %q not found", id)
	}
	sidecarPath := filepath.Join(dir, id+".json")
	entry := config.WASMPluginEntry{
		Name:    id,
		File:    id + ".wasm",
		Enabled: enabled,
		Hooks:   []string{"request_json"},
	}
	if raw, err := os.ReadFile(sidecarPath); err == nil {
		_ = json.Unmarshal(raw, &entry)
	}
	entry.File = id + ".wasm"
	entry.Enabled = enabled
	rawOut, err := json.MarshalIndent(entry, "", "  ")
	if err != nil {
		return err
	}
	if err := atomicWriteFile(sidecarPath, append(rawOut, '\n'), 0o644); err != nil {
		return err
	}
	_ = m.cfgMgr.Update(func(c *config.Config) error {
		for i := range c.Plugins.Entries {
			if filepath.Base(c.Plugins.Entries[i].File) == id+".wasm" {
				c.Plugins.Entries[i].Enabled = enabled
			}
		}
		return nil
	})
	return m.Reload(ctx)
}

// Uninstall deletes an installed plugin's .wasm and sidecar .json files from plugins.dir and reloads.
func (m *Manager) Uninstall(ctx context.Context, pluginID string) error {
	id := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(pluginID), ".wasm"))
	if !validPluginIDRe.MatchString(id) {
		return fmt.Errorf("invalid plugin id %q", pluginID)
	}
	dir := m.cfgMgr.Get().Plugins.Dir
	_ = os.Remove(filepath.Join(dir, id+".wasm"))
	_ = os.Remove(filepath.Join(dir, id+".json"))
	_ = m.cfgMgr.Update(func(c *config.Config) error {
		kept := c.Plugins.Entries[:0]
		for _, e := range c.Plugins.Entries {
			if filepath.Base(e.File) != id+".wasm" {
				kept = append(kept, e)
			}
		}
		c.Plugins.Entries = kept
		return nil
	})
	return m.Reload(ctx)
}

func normalizeHookName(h string) string {
	switch strings.ToLower(strings.TrimSpace(h)) {
	case "request_json", "onbeforerequest", "onrequestnormalized":
		return "request_json"
	case "sse_text", "onstreamchunk", "onafterresponse":
		return "sse_text"
	case "usage_settled", "onbillingsettled":
		return "usage_settled"
	default:
		return strings.ToLower(strings.TrimSpace(h))
	}
}

func normalizeHooks(hooks []string) []string {
	seen := make(map[string]bool)
	out := make([]string, 0, len(hooks))
	for _, h := range hooks {
		norm := normalizeHookName(h)
		if norm == "" || seen[norm] {
			continue
		}
		seen[norm] = true
		out = append(out, norm)
	}
	return out
}

func atomicWriteFile(path string, data []byte, perm os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".gemmux-plugin-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Chmod(tmpName, perm); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return os.Rename(tmpName, path)
}
