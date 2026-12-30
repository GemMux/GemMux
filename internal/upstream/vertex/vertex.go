// Package vertex dispatches requests to Google Cloud Vertex AI using official
// googleapis.com regional endpoints, cached OAuth2/JWT/ADC/Express credentials,
// and unified HTTP(S)/SOCKS5 proxy_url tunneling (including OAuth2 token exchange).
package vertex

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"

	"github.com/gemmux/gemmux/internal/config"
	"github.com/gemmux/gemmux/internal/upstream/proxy"
	"github.com/gemmux/gemmux-sdk/vertexnorm"
)

const cloudPlatformScope = "https://www.googleapis.com/auth/cloud-platform"

// Transport manages Vertex AI OAuth2 token caches and dispatches requests.
type Transport struct {
	pool         *proxy.Pool
	mu           sync.RWMutex
	sources      map[string]oauth2.TokenSource
	probeBaseURL string // test-only override; production strictly uses official googleapis.com hosts
}

// New creates a Vertex AI transport backed by a shared proxy pool.
func New(pool *proxy.Pool) *Transport {
	return &Transport{
		pool:    pool,
		sources: make(map[string]oauth2.TokenSource),
	}
}

// Do executes a normalized AI Studio style request against a Vertex AI channel.
func (t *Transport) Do(
	ctx context.Context,
	ch *config.VertexChannel,
	upstreamModel string,
	method string,
	aiStudioPath string,
	rawQuery string,
	headers http.Header,
	body []byte,
) (*http.Response, string, error) {
	client, err := t.pool.ClientFor(ch.ProxyURL)
	if err != nil {
		return nil, "", fmt.Errorf("vertex proxy init: %w", err)
	}

	var targetURL string
	var bearerToken string

	if strings.EqualFold(ch.AuthType, "express") {
		targetURL, err = vertexnorm.BuildVertexExpressURL(aiStudioPath, rawQuery, ch.ExpressAPIKey)
		if err != nil {
			return nil, "", err
		}
	} else {
		loc := vertexnorm.RegionForModel(upstreamModel, ch.DefaultLocation)
		targetURL, err = vertexnorm.BuildVertexURL(ch.ProjectID, loc, aiStudioPath, rawQuery)
		if err != nil {
			return nil, "", err
		}
		tok, err := t.accessToken(ctx, ch, client)
		if err != nil {
			return nil, targetURL, fmt.Errorf("vertex oauth2 token: %w", err)
		}
		bearerToken = tok
	}

	// Ensure Vertex mandatory contents[].role="user" for :generateContent requests if omitted.
	sendBody := body
	if len(body) > 0 && (strings.Contains(aiStudioPath, "GenerateContent") || strings.Contains(aiStudioPath, "generateContent")) {
		if patched, changed, err := vertexnorm.EnsureVertexContentRoles(body); err == nil && changed {
			sendBody = patched
		}
	}

	req, err := http.NewRequestWithContext(ctx, method, targetURL, bytes.NewReader(sendBody))
	if err != nil {
		return nil, targetURL, err
	}
	copyForwardHeaders(req.Header, headers)
	if req.Header.Get("Content-Type") == "" && len(sendBody) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}

	req.Header.Del("Authorization")
	req.Header.Del("x-goog-api-key")
	req.Header.Del("x-api-key")
	if bearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+bearerToken)
	}

	resp, err := client.Do(req)
	return resp, targetURL, err
}

// AccessToken returns a cached OAuth2 Bearer token for ch using its configured proxy_url.
func (t *Transport) AccessToken(ctx context.Context, ch *config.VertexChannel) (string, error) {
	if strings.EqualFold(ch.AuthType, "express") {
		return "", nil
	}
	client, err := t.pool.ClientFor(ch.ProxyURL)
	if err != nil {
		return "", err
	}
	return t.accessToken(ctx, ch, client)
}

// HTTPClient returns the pooled proxy-aware HTTP client for ch.
func (t *Transport) HTTPClient(ch *config.VertexChannel) (*http.Client, error) {
	return t.pool.ClientFor(ch.ProxyURL)
}

// SetProbeBaseURLForTesting overrides the Google Cloud probe endpoint in unit tests.
func (t *Transport) SetProbeBaseURLForTesting(baseURL string) {
	t.mu.Lock()
	t.probeBaseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	t.mu.Unlock()
}

// Probe validates Vertex AI channel authentication (service_account, adc, or express)
// and performs a lightweight authenticated Google Cloud check over the channel's proxy_url.
func (t *Transport) Probe(ctx context.Context, ch *config.VertexChannel) (string, error) {
	if ch == nil {
		return "", fmt.Errorf("vertex channel configuration is required")
	}
	client, err := t.pool.ClientFor(ch.ProxyURL)
	if err != nil {
		return "", fmt.Errorf("vertex proxy init: %w", err)
	}

	authType := strings.ToLower(strings.TrimSpace(ch.AuthType))
	if authType == "" {
		switch {
		case strings.TrimSpace(ch.ExpressAPIKey) != "":
			authType = "express"
		case strings.TrimSpace(ch.CredentialsJSON) != "" || strings.TrimSpace(ch.CredentialsFile) != "":
			authType = "service_account"
		default:
			authType = "adc"
		}
	}

	t.mu.RLock()
	overrideBase := t.probeBaseURL
	t.mu.RUnlock()

	if authType == "express" {
		key := strings.TrimSpace(ch.ExpressAPIKey)
		if key == "" {
			return "aiplatform.googleapis.com", fmt.Errorf("vertex express channel %q requires express_api_key", ch.ID)
		}
		if config.IsPlaceholderSecret(key) {
			return "aiplatform.googleapis.com", fmt.Errorf("vertex express channel %q uses a placeholder express_api_key", ch.ID)
		}
		var targetURL string
		if overrideBase != "" {
			targetURL = overrideBase + "/v1beta/models?pageSize=1&key=" + url.QueryEscape(key)
		} else {
			targetURL, err = vertexnorm.BuildVertexExpressURL("/v1beta/models", "pageSize=1", key)
			if err != nil {
				return "aiplatform.googleapis.com", err
			}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
		if err != nil {
			return "aiplatform.googleapis.com", err
		}
		resp, err := client.Do(req)
		if err != nil {
			return "aiplatform.googleapis.com", fmt.Errorf("vertex express probe failed: %w", err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return "aiplatform.googleapis.com", nil
		}
		if resp.StatusCode == http.StatusUnauthorized ||
			resp.StatusCode == http.StatusForbidden ||
			(resp.StatusCode == http.StatusBadRequest && bytes.Contains(body, []byte("API_KEY_INVALID"))) {
			return "aiplatform.googleapis.com", fmt.Errorf("vertex express authentication failed (HTTP %d)", resp.StatusCode)
		}
		return "aiplatform.googleapis.com", fmt.Errorf("vertex express probe returned HTTP %d", resp.StatusCode)
	}

	if strings.TrimSpace(ch.ProjectID) == "" {
		return "", fmt.Errorf("vertex channel %q requires project_id", ch.ID)
	}

	probeCh := *ch
	probeCh.AuthType = authType
	ts, err := t.buildTokenSource(&probeCh, client)
	if err != nil {
		return "", fmt.Errorf("vertex %s authentication failed: %w", authType, err)
	}
	tok, err := ts.Token()
	if err != nil {
		return "", fmt.Errorf("vertex %s token exchange failed: %w", authType, err)
	}

	loc := strings.TrimSpace(ch.DefaultLocation)
	if loc == "" {
		loc = "global"
	}
	endpoint := "aiplatform.googleapis.com"
	baseURL := "https://aiplatform.googleapis.com"
	if loc != "global" {
		endpoint = fmt.Sprintf("%s-aiplatform.googleapis.com", loc)
		baseURL = "https://" + endpoint
	}
	if overrideBase != "" {
		baseURL = overrideBase
	}
	targetURL := fmt.Sprintf("%s/v1/projects/%s/locations/%s", baseURL, url.PathEscape(ch.ProjectID), url.PathEscape(loc))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return endpoint, err
	}
	req.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	resp, err := client.Do(req)
	if err != nil {
		return endpoint, fmt.Errorf("vertex connectivity check failed: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return endpoint, nil
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return endpoint, fmt.Errorf("vertex authentication/permission denied for project %q in %q (HTTP %d)", ch.ProjectID, loc, resp.StatusCode)
	}
	if resp.StatusCode == http.StatusNotFound {
		return endpoint, fmt.Errorf("vertex project %q or location %q not found (HTTP 404)", ch.ProjectID, loc)
	}
	return endpoint, fmt.Errorf("vertex probe returned HTTP %d", resp.StatusCode)
}

func (t *Transport) accessToken(ctx context.Context, ch *config.VertexChannel, proxyClient *http.Client) (string, error) {
	cacheKey := tokenCacheKey(ch)

	t.mu.RLock()
	ts, ok := t.sources[cacheKey]
	t.mu.RUnlock()

	if !ok {
		var err error
		ts, err = t.buildTokenSource(ch, proxyClient)
		if err != nil {
			return "", err
		}
		t.mu.Lock()
		t.sources[cacheKey] = ts
		t.mu.Unlock()
	}

	tok, err := ts.Token()
	if err != nil {
		return "", err
	}
	return tok.AccessToken, nil
}

func (t *Transport) buildTokenSource(ch *config.VertexChannel, proxyClient *http.Client) (oauth2.TokenSource, error) {
	// Inject the channel's proxyClient into oauth2 so oauth2.googleapis.com/token
	// tunnels through the same SOCKS5/HTTP proxy in restricted network environments.
	oauthCtx := context.WithValue(context.Background(), oauth2.HTTPClient, proxyClient)

	switch strings.ToLower(strings.TrimSpace(ch.AuthType)) {
	case "service_account":
		var rawJSON []byte
		if strings.TrimSpace(ch.CredentialsJSON) != "" {
			rawJSON = []byte(ch.CredentialsJSON)
		} else if strings.TrimSpace(ch.CredentialsFile) != "" {
			b, err := os.ReadFile(ch.CredentialsFile)
			if err != nil {
				return nil, fmt.Errorf("read vertex credentials_file: %w", err)
			}
			rawJSON = b
		} else {
			return nil, fmt.Errorf("vertex channel %q requires credentials_file or credentials_json", ch.ID)
		}
		jwtCfg, err := google.JWTConfigFromJSON(rawJSON, cloudPlatformScope)
		if err != nil {
			return nil, fmt.Errorf("parse vertex service account json: %w", err)
		}
		return oauth2.ReuseTokenSource(nil, jwtCfg.TokenSource(oauthCtx)), nil

	case "adc", "":
		ts, err := google.DefaultTokenSource(oauthCtx, cloudPlatformScope)
		if err != nil {
			return nil, fmt.Errorf("vertex ADC token source: %w", err)
		}
		return oauth2.ReuseTokenSource(nil, ts), nil

	default:
		return nil, fmt.Errorf("unsupported vertex auth_type %q", ch.AuthType)
	}
}

func tokenCacheKey(ch *config.VertexChannel) string {
	h := sha256.New()
	_, _ = h.Write([]byte(ch.ID + "|" + ch.AuthType + "|" + ch.CredentialsFile + "|" + ch.CredentialsJSON + "|" + ch.ProxyURL))
	return hex.EncodeToString(h.Sum(nil))
}

func copyForwardHeaders(dst, src http.Header) {
	if src == nil {
		return
	}
	for k, vals := range src {
		switch strings.ToLower(k) {
		case "host", "content-length", "connection", "keep-alive", "proxy-authenticate",
			"proxy-authorization", "te", "trailers", "transfer-encoding", "upgrade",
			"authorization", "x-goog-api-key", "x-api-key", "accept-encoding":
			continue
		}
		for _, v := range vals {
			dst.Add(k, v)
		}
	}
}
