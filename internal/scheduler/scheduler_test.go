package scheduler

import (
	"net/http"
	"testing"
	"time"

	"github.com/gemmux/gemmux/internal/config"
)

func TestSchedulerRPDvsRPMAndThoughtSignatureIsolation(t *testing.T) {
	cfg := &config.Config{
		Upstreams: config.UpstreamsConfig{
			AIStudio: []config.AIStudioChannel{
				{
					ID:       "ais-free",
					Enabled:  true,
					Priority: 0,
					Weight:   1,
					Keys: []config.AIStudioKey{
						{ID: "k1", APIKey: "secret1", ProjectID: "proj-a", Tier: "free", Enabled: true},
						{ID: "k2", APIKey: "secret2", ProjectID: "proj-b", Tier: "free", Enabled: true},
					},
				},
			},
			Vertex: []config.VertexChannel{
				{
					ID:        "vtx-fallback",
					Enabled:   true,
					Priority:  2,
					Weight:    1,
					ProjectID: "gcp-prod",
					AuthType:  "express",
				},
			},
		},
	}

	s := New()
	fixedNow := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	s.nowFunc = func() time.Time { return fixedNow }

	// Normal request picks P0 AI Studio first.
	c1, err := s.Select(cfg, SelectConstraints{UpstreamModel: "gemini-4-hydrogen"})
	if err != nil || c1.BackendFamily != "aistudio" {
		t.Fatalf("expected aistudio P0 first, got %+v err=%v", c1, err)
	}

	// Simulate RPD daily quota exhaustion on k1 -> sleeps until Pacific Midnight!
	s.ReportFailure(c1, http.StatusTooManyRequests, nil, []byte(`{"error":{"message":"Quota exceeded for GenerateRequestsPerDayPerProjectPerModel-FreeTier"}}`))

	snap := s.HealthSnapshot(cfg)
	var k1State string
	for _, st := range snap {
		if st.KeyID == c1.KeyID {
			k1State = st.State
			if st.CooldownUntil == nil || st.CooldownUntil.Sub(fixedNow) < time.Hour {
				t.Fatalf("expected RPD cooldown until PT midnight (>1h), got %v", st.CooldownUntil)
			}
		}
	}
	if k1State != "rpd_sleep" {
		t.Fatalf("expected rpd_sleep state, got %q", k1State)
	}

	// Simulate RPM on the second key too.
	c2, err := s.Select(cfg, SelectConstraints{UpstreamModel: "gemini-4-hydrogen"})
	if err != nil || c2.KeyID == c1.KeyID {
		t.Fatalf("expected second healthy key, got %+v err=%v", c2, err)
	}
	s.ReportFailure(c2, http.StatusTooManyRequests, nil, []byte(`{"error":{"message":"Rate limit per minute"}}`))

	// Without thoughtSignature lock, scheduler falls back to P2 Vertex!
	c3, err := s.Select(cfg, SelectConstraints{UpstreamModel: "gemini-4-hydrogen"})
	if err != nil || c3.BackendFamily != "vertex" {
		t.Fatalf("expected fallback to vertex P2, got %+v err=%v", c3, err)
	}

	// WITH thoughtSignature family lock ("aistudio"), scheduler MUST refuse cross-backend failover to Vertex!
	if _, err := s.Select(cfg, SelectConstraints{
		UpstreamModel:    "gemini-4-hydrogen",
		PinBackendFamily: "aistudio",
	}); err == nil {
		t.Fatalf("expected ErrNoAvailableCandidate when pinned to aistudio and all aistudio keys are cooling down")
	}
}
