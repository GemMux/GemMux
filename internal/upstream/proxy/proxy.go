// Package proxy builds pooled HTTP clients with optional HTTP(S) or SOCKS5(H)
// proxy tunneling shared across AI Studio, Vertex AI inference, OAuth2 token
// refresh, and upstream model discovery.
package proxy

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	xproxy "golang.org/x/net/proxy"
)

// Pool caches keep-alive *http.Client instances keyed by proxyURL.
type Pool struct {
	mu      sync.RWMutex
	clients map[string]*http.Client
}

// NewPool creates a reusable transport pool.
func NewPool() *Pool {
	return &Pool{
		clients: make(map[string]*http.Client),
	}
}

// ClientFor returns a pooled *http.Client configured with proxyURL (empty = direct/env proxy).
// Note: Streaming responses must NOT set a whole-request http.Client.Timeout;
// timeouts are enforced at dial, TLS handshake, and response-header phases.
func (p *Pool) ClientFor(proxyURL string) (*http.Client, error) {
	key := strings.TrimSpace(proxyURL)

	p.mu.RLock()
	if c, ok := p.clients[key]; ok {
		p.mu.RUnlock()
		return c, nil
	}
	p.mu.RUnlock()

	tr, err := buildTransport(key)
	if err != nil {
		return nil, err
	}
	client := &http.Client{
		Transport: tr,
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	if existing, ok := p.clients[key]; ok {
		return existing, nil
	}
	p.clients[key] = client
	return client, nil
}

func buildTransport(proxyURL string) (*http.Transport, error) {
	baseDialer := &net.Dialer{
		Timeout:   15 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	tr := &http.Transport{
		DialContext:           baseDialer.DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          256,
		MaxIdleConnsPerHost:   64,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		// Do not set a short ResponseHeaderTimeout because Deep Research / thinking
		// non-streaming calls can think for minutes before first byte.
	}

	if proxyURL == "" {
		tr.Proxy = http.ProxyFromEnvironment
		return tr, nil
	}

	u, err := url.Parse(proxyURL)
	if err != nil {
		return nil, errors.New("invalid proxy_url")
	}

	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		tr.Proxy = http.ProxyURL(u)
		return tr, nil
	case "socks5", "socks5h":
		dialer, err := xproxy.FromURL(u, baseDialer)
		if err != nil {
			return nil, fmt.Errorf("socks5 proxy %q: %s", sanitizeParsedURL(u), SanitizeError(err))
		}
		if ctxDialer, ok := dialer.(xproxy.ContextDialer); ok {
			tr.DialContext = ctxDialer.DialContext
		} else {
			tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
				return dialer.Dial(network, addr)
			}
		}
		tr.Proxy = nil
		return tr, nil
	default:
		return nil, fmt.Errorf("unsupported proxy scheme %q (use http, https, socks5, or socks5h)", u.Scheme)
	}
}

var embeddedURLPattern = regexp.MustCompile(`(?i)\b(?:https?|socks5h?)://[^\s"'<>]+`)

// SanitizeError formats err while stripping URL query strings and embedded
// userinfo credentials from both *url.Error values and any nested HTTP(S) or
// SOCKS5(H) URLs appearing inside the error text.
func SanitizeError(err error) string {
	if err == nil {
		return ""
	}
	if uErr, ok := err.(*url.Error); ok {
		return sanitizeURLError(uErr)
	}
	msg := err.Error()
	var uErr *url.Error
	if errors.As(err, &uErr) && uErr != nil {
		if raw := uErr.Error(); raw != "" {
			msg = strings.ReplaceAll(msg, raw, sanitizeURLError(uErr))
		}
	}
	return sanitizeEmbeddedURLs(msg)
}

func sanitizeURLError(uErr *url.Error) string {
	cleanURL := sanitizeRawURL(uErr.URL)
	cleanInner := SanitizeError(uErr.Err)
	if cleanInner == "" {
		return fmt.Sprintf("%s %q", uErr.Op, cleanURL)
	}
	return fmt.Sprintf("%s %q: %s", uErr.Op, cleanURL, cleanInner)
}

func sanitizeEmbeddedURLs(msg string) string {
	return embeddedURLPattern.ReplaceAllStringFunc(msg, func(match string) string {
		trimmed := strings.TrimRight(match, ":,;)]}")
		suffix := match[len(trimmed):]
		return sanitizeRawURL(trimmed) + suffix
	})
}

func sanitizeRawURL(raw string) string {
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" {
		if idx := strings.Index(raw, "://"); idx > 0 {
			return raw[:idx+3] + "<redacted>"
		}
		return "<redacted>"
	}
	return sanitizeParsedURL(u)
}

func sanitizeParsedURL(u *url.URL) string {
	if u == nil {
		return ""
	}
	cloned := *u
	cloned.User = nil
	cloned.RawQuery = ""
	cloned.ForceQuery = false
	return cloned.String()
}
