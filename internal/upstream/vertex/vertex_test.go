package vertex

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"golang.org/x/oauth2"

	"github.com/gemmux/gemmux/internal/config"
	"github.com/gemmux/gemmux/internal/upstream/proxy"
)

func TestTransportProbeExpressAndServiceAccountErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("key") == "valid-express-key" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"models":[]}`))
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"message":"API_KEY_INVALID"}}`))
	}))
	defer srv.Close()

	tr := New(proxy.NewPool())
	tr.SetProbeBaseURLForTesting(srv.URL)

	// 1. Valid Express key succeeds.
	ep, err := tr.Probe(context.Background(), &config.VertexChannel{
		ID:            "vtx-express",
		AuthType:      "express",
		ExpressAPIKey: "valid-express-key",
	})
	if err != nil {
		t.Fatalf("expected express probe to succeed, got %v", err)
	}
	if ep != "aiplatform.googleapis.com" {
		t.Fatalf("unexpected endpoint %q", ep)
	}

	// 2. Unauthorized Express key fails without leaking raw key.
	_, err = tr.Probe(context.Background(), &config.VertexChannel{
		ID:            "vtx-express-bad",
		AuthType:      "express",
		ExpressAPIKey: "bad-secret-express-key-777",
	})
	if err == nil {
		t.Fatalf("expected unauthorized express probe to fail")
	}
	if strings.Contains(err.Error(), "bad-secret-express-key-777") {
		t.Fatalf("probe error leaked raw express key: %v", err)
	}

	// 3. Placeholder Express key rejected before network call.
	_, err = tr.Probe(context.Background(), &config.VertexChannel{
		ID:            "vtx-express-ph",
		AuthType:      "express",
		ExpressAPIKey: "AIzaSy-REPLACE-ME",
	})
	if err == nil || !strings.Contains(err.Error(), "placeholder") {
		t.Fatalf("expected placeholder error, got %v", err)
	}

	// 4. Service Account with missing credentials_file returns explicit file error.
	_, err = tr.Probe(context.Background(), &config.VertexChannel{
		ID:              "vtx-sa-missing",
		ProjectID:       "demo-proj",
		AuthType:        "service_account",
		CredentialsFile: filepath.Join(t.TempDir(), "missing-sa.json"),
	})
	if err == nil || !strings.Contains(err.Error(), "credentials_file") {
		t.Fatalf("expected credentials_file error, got %v", err)
	}

	// 5. Missing project_id for service_account fails cleanly.
	_, err = tr.Probe(context.Background(), &config.VertexChannel{
		ID:       "vtx-no-proj",
		AuthType: "service_account",
	})
	if err == nil || !strings.Contains(err.Error(), "project_id") {
		t.Fatalf("expected project_id error, got %v", err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestTransportDoSanitizesForwardHeaders(t *testing.T) {
	pool := proxy.NewPool()
	client, err := pool.ClientFor("")
	if err != nil {
		t.Fatalf("ClientFor: %v", err)
	}

	var captured http.Header
	client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		captured = r.Header.Clone()
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(`{"candidates":[]}`)),
			Request:    r,
		}, nil
	})

	tr := New(pool)
	ch := &config.VertexChannel{
		ID:              "vtx-test",
		ProjectID:       "real-billing-project",
		DefaultLocation: "us-central1",
		AuthType:        "service_account",
	}
	tr.sources[tokenCacheKey(ch)] = oauth2.StaticTokenSource(&oauth2.Token{
		AccessToken: "vertex-oauth2-token",
	})

	src := http.Header{
		"Content-Type":        {"application/json"},
		"Accept":              {"text/event-stream", "application/json"},
		"X-Goog-Api-Client":   {"genai-py/1.0.0"},
		"X-Custom-Plugin":     {"active"},
		"Cookie":              {"session=secret-cookie"},
		"X-Admin-Secret":      {"super-admin-secret"},
		"X-Goog-User-Project": {"attacker-billing-project"},
		"Forwarded":           {"for=198.51.100.7;proto=https"},
		"X-Forwarded-For":     {"198.51.100.7"},
		"X-Forwarded-Proto":   {"https"},
		"X-Real-Ip":           {"198.51.100.7"},
		"Authorization":       {"Bearer client-gemmux-token"},
		"X-Goog-Api-Key":      {"client-api-key"},
		"X-Api-Key":           {"client-x-api-key"},
		"Connection":          {"keep-alive, X-Hop-Header"},
		"X-Hop-Header":        {"hop-secret"},
	}
	srcBefore := src.Clone()

	resp, _, err := tr.Do(
		context.Background(),
		ch,
		"gemini-2.5-flash",
		http.MethodPost,
		"/v1beta/models/gemini-2.5-flash:generateContent",
		"",
		src,
		[]byte(`{"contents":[{"parts":[{"text":"hi"}]}]}`),
	)
	if err != nil {
		t.Fatalf("Transport.Do: %v", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)

	// Verify caller header map was not mutated.
	if !reflect.DeepEqual(src, srcBefore) {
		t.Fatalf("caller headers mutated:\ngot:  %#v\nwant: %#v", src, srcBefore)
	}

	// Verify blocked headers were stripped.
	for _, blocked := range []string{
		"Cookie",
		"X-Admin-Secret",
		"X-Goog-User-Project",
		"Forwarded",
		"X-Forwarded-For",
		"X-Forwarded-Proto",
		"X-Real-Ip",
		"X-Goog-Api-Key",
		"X-Api-Key",
		"Connection",
		"X-Hop-Header",
	} {
		if vals := captured.Values(blocked); len(vals) > 0 {
			t.Errorf("blocked header %q leaked upstream with values %v", blocked, vals)
		}
	}

	// Verify Vertex OAuth2 bearer token was attached instead of client Authorization.
	if got := captured.Get("Authorization"); got != "Bearer vertex-oauth2-token" {
		t.Errorf("Authorization = %q, want %q", got, "Bearer vertex-oauth2-token")
	}

	// Verify safe headers and repeated values were preserved.
	if got := captured.Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", got)
	}
	if got := captured.Values("Accept"); !reflect.DeepEqual(got, []string{"text/event-stream", "application/json"}) {
		t.Errorf("Accept = %v, want [text/event-stream application/json]", got)
	}
	if got := captured.Get("X-Goog-Api-Client"); got != "genai-py/1.0.0" {
		t.Errorf("X-Goog-Api-Client = %q, want genai-py/1.0.0", got)
	}
	if got := captured.Get("X-Custom-Plugin"); got != "active" {
		t.Errorf("X-Custom-Plugin = %q, want active", got)
	}
}
