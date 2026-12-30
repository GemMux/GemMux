package vertex

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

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
