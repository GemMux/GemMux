package proxy

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"testing"
)

func TestSanitizeError(t *testing.T) {
	t.Run("nil error", func(t *testing.T) {
		if got := SanitizeError(nil); got != "" {
			t.Fatalf("expected empty string, got %q", got)
		}
	})

	t.Run("vertex express url.Error strips query params", func(t *testing.T) {
		err := &url.Error{
			Op:  "Post",
			URL: "https://aiplatform.googleapis.com/v1/publishers/google/models/gemini-2.5-flash:generateContent?key=AIzaSySecretExpressKey&alt=sse",
			Err: errors.New("dial tcp 127.0.0.1:443: connect: connection refused"),
		}
		got := SanitizeError(err)
		if strings.Contains(got, "AIzaSySecretExpressKey") || strings.Contains(got, "key=") || strings.Contains(got, "alt=sse") {
			t.Fatalf("query secret leaked in sanitized error: %q", got)
		}
		if !strings.Contains(got, "https://aiplatform.googleapis.com/v1/publishers/google/models/gemini-2.5-flash:generateContent") {
			t.Fatalf("expected sanitized target URL preserved, got %q", got)
		}
		if !strings.Contains(got, "connection refused") {
			t.Fatalf("expected network diagnostic preserved, got %q", got)
		}
	})

	t.Run("wrapped url.Error with embedded proxy credentials", func(t *testing.T) {
		inner := &url.Error{
			Op:  "Get",
			URL: "http://generativelanguage.googleapis.com/v1beta/models?key=super-secret&pageSize=200",
			Err: errors.New("http: error connecting to proxy http://alice:s3cr3tPass@127.0.0.1:8080: dial tcp 127.0.0.1:8080: connect: connection refused"),
		}
		wrapped := fmt.Errorf("upstream fetch failed: %w", inner)
		got := SanitizeError(wrapped)
		for _, forbidden := range []string{"super-secret", "pageSize=200", "alice", "s3cr3tPass"} {
			if strings.Contains(got, forbidden) {
				t.Fatalf("secret %q leaked in sanitized error: %q", forbidden, got)
			}
		}
		if !strings.Contains(got, "http://127.0.0.1:8080:") {
			t.Fatalf("expected proxy host and trailing colon preserved, got %q", got)
		}
		if !strings.Contains(got, "http://generativelanguage.googleapis.com/v1beta/models") {
			t.Fatalf("expected sanitized target URL preserved, got %q", got)
		}
		if !strings.Contains(got, "connection refused") {
			t.Fatalf("expected dial error diagnostic preserved, got %q", got)
		}
	})

	t.Run("nested socks5 and https proxy URLs", func(t *testing.T) {
		err := errors.New("socks5h://bob:topsecret@proxy.internal:1080?token=abc failed while forwarding to https://user:pass@api.example.com/v1?key=xyz")
		got := SanitizeError(err)
		for _, forbidden := range []string{"bob", "topsecret", "token=abc", "user", "pass", "key=xyz"} {
			if strings.Contains(got, forbidden) {
				t.Fatalf("secret %q leaked in sanitized error: %q", forbidden, got)
			}
		}
		if !strings.Contains(got, "socks5h://proxy.internal:1080") {
			t.Fatalf("expected sanitized socks5h URL, got %q", got)
		}
		if !strings.Contains(got, "https://api.example.com/v1") {
			t.Fatalf("expected sanitized https URL, got %q", got)
		}
	})

	t.Run("malformed URL inside url.Error never leaks credentials", func(t *testing.T) {
		err := &url.Error{
			Op:  "parse",
			URL: "http://alice:p%ss@bad host:8080",
			Err: errors.New("invalid host"),
		}
		got := SanitizeError(err)
		for _, forbidden := range []string{"alice", "p%ss", "bad host"} {
			if strings.Contains(got, forbidden) {
				t.Fatalf("secret %q leaked in sanitized error: %q", forbidden, got)
			}
		}
		if !strings.Contains(got, "http://<redacted>") {
			t.Fatalf("expected redacted fallback URL, got %q", got)
		}
	})
}

func TestPoolClientForSanitizesProxyErrors(t *testing.T) {
	pool := NewPool()

	malformedURLs := []string{
		"http://alice:s3cr3t@bad host:8080",
		"http://alice:p%ss@proxy.local:8080",
		"socks5://bob:hunter2@127.0.0.1:badport:extra",
	}
	for _, raw := range malformedURLs {
		_, err := pool.ClientFor(raw)
		if err == nil {
			t.Fatalf("expected error for malformed proxy_url %q", raw)
		}
		msg := err.Error()
		for _, forbidden := range []string{"alice", "s3cr3t", "p%ss", "bob", "hunter2"} {
			if strings.Contains(msg, forbidden) {
				t.Fatalf("ClientFor(%q) leaked secret %q in error: %q", raw, forbidden, msg)
			}
		}
	}

	_, err := pool.ClientFor("ftp://alice:s3cr3t@proxy.local:21")
	if err == nil {
		t.Fatalf("expected error for unsupported proxy scheme")
	}
	if strings.Contains(err.Error(), "alice") || strings.Contains(err.Error(), "s3cr3t") {
		t.Fatalf("unsupported scheme error leaked credentials: %q", err.Error())
	}
}
