// Package aistudio dispatches requests to Google AI Studio (Gemini Developer API)
// supporting custom reverse-proxy base_url and HTTP(S)/SOCKS5 proxy_url.
package aistudio

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/gemmux/gemmux/internal/config"
	"github.com/gemmux/gemmux/internal/upstream/proxy"
)

// Transport sends HTTP requests to AI Studio channels.
type Transport struct {
	pool *proxy.Pool
}

// New creates an AI Studio transport backed by a shared proxy pool.
func New(pool *proxy.Pool) *Transport {
	return &Transport{pool: pool}
}

// BuildURL constructs the final AI Studio URL honoring custom base_url.
func BuildURL(ch *config.AIStudioChannel, apiPath, rawQuery string) string {
	base := strings.TrimRight(ch.BaseURL, "/")
	if base == "" {
		base = "https://generativelanguage.googleapis.com"
	}
	if !strings.HasPrefix(apiPath, "/") {
		apiPath = "/" + apiPath
	}
	cleanedQuery := ""
	if rawQuery != "" {
		if q, err := url.ParseQuery(rawQuery); err == nil {
			q.Del("key")
			cleanedQuery = q.Encode()
		}
	}
	if cleanedQuery != "" {
		return base + apiPath + "?" + cleanedQuery
	}
	return base + apiPath
}

// Do executes a raw HTTP request against an AI Studio API key.
// isOpenAICompat switches auth header to Authorization: Bearer for Google's /v1beta/openai/* endpoints.
func (t *Transport) Do(
	ctx context.Context,
	ch *config.AIStudioChannel,
	key *config.AIStudioKey,
	method string,
	apiPath string,
	rawQuery string,
	headers http.Header,
	body []byte,
	isOpenAICompat bool,
) (*http.Response, string, error) {
	client, err := t.pool.ClientFor(ch.ProxyURL)
	if err != nil {
		return nil, "", fmt.Errorf("aistudio proxy init: %w", err)
	}
	targetURL := BuildURL(ch, apiPath, rawQuery)

	var bodyReader *bytes.Reader
	if len(body) > 0 {
		bodyReader = bytes.NewReader(body)
	} else {
		bodyReader = bytes.NewReader(nil)
	}

	req, err := http.NewRequestWithContext(ctx, method, targetURL, bodyReader)
	if err != nil {
		return nil, targetURL, err
	}
	copyForwardHeaders(req.Header, headers)
	if req.Header.Get("Content-Type") == "" && len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}

	// Never forward client's GemMux credentials upstream.
	req.Header.Del("Authorization")
	req.Header.Del("x-goog-api-key")
	req.Header.Del("x-api-key")

	if isOpenAICompat {
		req.Header.Set("Authorization", "Bearer "+key.APIKey)
	} else {
		req.Header.Set("x-goog-api-key", key.APIKey)
	}

	resp, err := client.Do(req)
	return resp, targetURL, err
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
