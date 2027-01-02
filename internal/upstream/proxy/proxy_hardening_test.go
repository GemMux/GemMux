package proxy

import (
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

func TestPoolDisablesAutomaticRedirects(t *testing.T) {
	targetHit := false
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHit = true
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	defer redirector.Close()

	pool := NewPool()
	client, err := pool.ClientFor("")
	if err != nil {
		t.Fatalf("ClientFor: %v", err)
	}
	req, _ := http.NewRequest(http.MethodGet, redirector.URL, nil)
	req.Header.Set("Authorization", "Bearer secret-token")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("client.Do: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("expected 302 returned directly without following redirect, got %d", resp.StatusCode)
	}
	if targetHit {
		t.Fatalf("redirect target was unexpectedly contacted; credentials could leak across hosts")
	}
}

func TestIsBlockedSSRFIP(t *testing.T) {
	blocked := []string{
		"127.0.0.1",
		"10.0.0.1",
		"172.16.0.5",
		"192.168.1.1",
		"169.254.169.254",
		"100.64.0.1",
		"0.0.0.0",
		"::1",
		"fe80::1",
		"fc00::1",
	}
	for _, s := range blocked {
		if !IsBlockedSSRFIP(net.ParseIP(s)) {
			t.Errorf("expected %s to be blocked as non-public SSRF IP", s)
		}
	}
	allowed := []string{"8.8.8.8", "1.1.1.1", "142.250.190.46", "2606:4700:4700::1111"}
	for _, s := range allowed {
		if IsBlockedSSRFIP(net.ParseIP(s)) {
			t.Errorf("expected public IP %s to be allowed", s)
		}
	}
}

func TestCopyForwardHeaders(t *testing.T) {
	tests := []struct {
		name        string
		src         http.Header
		wantPresent http.Header
		wantAbsent  []string
	}{
		{
			name:        "nil src is a no-op",
			src:         nil,
			wantPresent: http.Header{},
		},
		{
			name:        "empty src is a no-op",
			src:         http.Header{},
			wantPresent: http.Header{},
		},
		{
			name: "strips sensitive credentials, billing override, and proxy-chain headers",
			src: http.Header{
				"Cookie":              {"session=abc"},
				"X-Admin-Secret":      {"admin-secret-123"},
				"X-Goog-User-Project": {"other-billing-proj"},
				"Forwarded":           {"for=192.0.2.43;proto=https"},
				"X-Forwarded-For":     {"203.0.113.195"},
				"X-Forwarded-Host":    {"attacker.example"},
				"X-Forwarded-Proto":   {"http"},
				"X-Forwarded-Custom":  {"custom-val"},
				"X-Real-Ip":           {"203.0.113.195"},
				"Authorization":       {"Bearer client-tok"},
				"X-Goog-Api-Key":      {"client-goog-key"},
				"X-Api-Key":           {"client-api-key"},
				"Content-Type":        {"application/json"},
				"Accept":              {"application/json"},
				"X-Goog-Api-Client":   {"gl-go/1.24"},
			},
			wantPresent: http.Header{
				"Content-Type":      {"application/json"},
				"Accept":            {"application/json"},
				"X-Goog-Api-Client": {"gl-go/1.24"},
			},
			wantAbsent: []string{
				"Cookie",
				"X-Admin-Secret",
				"X-Goog-User-Project",
				"Forwarded",
				"X-Forwarded-For",
				"X-Forwarded-Host",
				"X-Forwarded-Proto",
				"X-Forwarded-Custom",
				"X-Real-Ip",
				"Authorization",
				"X-Goog-Api-Key",
				"X-Api-Key",
			},
		},
		{
			name: "strips standard hop-by-hop and transport framing headers",
			src: http.Header{
				"Host":                {"proxy.local"},
				"Content-Length":      {"42"},
				"Accept-Encoding":     {"gzip, br"},
				"Connection":          {"keep-alive"},
				"Keep-Alive":          {"timeout=5"},
				"Proxy-Authenticate":  {"Basic"},
				"Proxy-Authorization": {"Basic secret"},
				"Te":                  {"trailers"},
				"Trailers":            {"X-Checksum"},
				"Transfer-Encoding":   {"chunked"},
				"Upgrade":             {"websocket"},
				"User-Agent":          {"gemmux-client/1.0"},
				"X-Server-Timeout":    {"120"},
			},
			wantPresent: http.Header{
				"User-Agent":       {"gemmux-client/1.0"},
				"X-Server-Timeout": {"120"},
			},
			wantAbsent: []string{
				"Host",
				"Content-Length",
				"Accept-Encoding",
				"Connection",
				"Keep-Alive",
				"Proxy-Authenticate",
				"Proxy-Authorization",
				"Te",
				"Trailers",
				"Transfer-Encoding",
				"Upgrade",
			},
		},
		{
			name: "strips multi-value Connection-nominated headers with mixed casing and extra spaces",
			src: http.Header{
				"Connection":          {"  X-Hop-One , , x-hop-two  ", "X-HOP-THREE"},
				"connection":          {"X-Non-Canonical-Hop"},
				"X-Hop-One":           {"secret-1"},
				"X-Hop-Two":           {"secret-2"},
				"x-hop-three":         {"secret-3"},
				"X-Non-Canonical-Hop": {"secret-4"},
				"X-Safe-Header":       {"keep-me"},
			},
			wantPresent: http.Header{
				"X-Safe-Header": {"keep-me"},
			},
			wantAbsent: []string{
				"Connection",
				"X-Hop-One",
				"X-Hop-Two",
				"X-Hop-Three",
				"X-Non-Canonical-Hop",
			},
		},
		{
			name: "strips non-canonical case variations of blocked headers",
			src: http.Header{
				"cookie":              {"a=b"},
				"x-admin-secret":      {"topsecret"},
				"X-GOOG-USER-PROJECT": {"spoof-project"},
				"X-FORWARDED-FOR":     {"1.2.3.4"},
				"x-real-ip":           {"1.2.3.4"},
				"FORWARDED":           {"for=1.2.3.4"},
				"X-Custom-Plugin":     {"v1", "v2"},
			},
			wantPresent: http.Header{
				"X-Custom-Plugin": {"v1", "v2"},
			},
			wantAbsent: []string{
				"Cookie",
				"X-Admin-Secret",
				"X-Goog-User-Project",
				"X-Forwarded-For",
				"X-Real-Ip",
				"Forwarded",
			},
		},
		{
			name: "preserves repeated values on allowed multi-value headers",
			src: http.Header{
				"Accept":        {"text/event-stream", "application/json"},
				"X-Custom-List": {"one", "two", "three"},
			},
			wantPresent: http.Header{
				"Accept":        {"text/event-stream", "application/json"},
				"X-Custom-List": {"one", "two", "three"},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var srcBefore http.Header
			if tc.src != nil {
				srcBefore = tc.src.Clone()
			}
			dst := make(http.Header)
			CopyForwardHeaders(dst, tc.src)

			if !reflect.DeepEqual(tc.src, srcBefore) {
				t.Fatalf("src header map was mutated:\ngot:  %#v\nwant: %#v", tc.src, srcBefore)
			}

			for _, absent := range tc.wantAbsent {
				if vals := dst.Values(absent); len(vals) > 0 {
					t.Errorf("expected header %q to be stripped, got %v", absent, vals)
				}
			}

			if !reflect.DeepEqual(dst, tc.wantPresent) {
				t.Errorf("dst headers mismatch:\ngot:  %#v\nwant: %#v", dst, tc.wantPresent)
			}
		})
	}

	t.Run("nil dst does not panic", func(t *testing.T) {
		CopyForwardHeaders(nil, http.Header{"Content-Type": {"application/json"}})
	})
}
