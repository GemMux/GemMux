package proxy

import (
	"net"
	"net/http"
	"net/http/httptest"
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
