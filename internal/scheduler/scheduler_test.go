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

func TestSchedulerHealthStartsUnverifiedAndTracksProbesAndInvalid(t *testing.T) {
	cfg := &config.Config{
		Upstreams: config.UpstreamsConfig{
			AIStudio: []config.AIStudioChannel{
				{
					ID:      "ais-1",
					Enabled: true,
					Keys: []config.AIStudioKey{
						{ID: "k-real", APIKey: "AIzaSyRealKey123456", Enabled: true},
						{ID: "k-placeholder", APIKey: "AIzaSy-REPLACE-ME", Enabled: true},
					},
				},
			},
			Vertex: []config.VertexChannel{
				{
					ID:              "vtx-missing",
					Enabled:         true,
					ProjectID:       "demo-proj",
					AuthType:        "service_account",
					CredentialsFile: "/nonexistent/path/service-account.json",
				},
			},
		},
	}

	s := New()
	snap := s.HealthSnapshot(cfg)
	stateByKey := make(map[string]KeyHealthStatus, len(snap))
	for _, st := range snap {
		stateByKey[st.UniqueKey] = st
	}

	if got := stateByKey["aistudio:ais-1:k-real"].State; got != "unverified" {
		t.Fatalf("expected untested key to start unverified, got %q", got)
	}
	if got := stateByKey["aistudio:ais-1:k-placeholder"].State; got != "invalid" {
		t.Fatalf("expected placeholder key to be invalid, got %q", got)
	}
	if got := stateByKey["vertex:vtx-missing:vertex-default"].State; got != "invalid" {
		t.Fatalf("expected missing credentials_file vertex channel to be invalid, got %q", got)
	}

	// Passing probe transitions key from unverified -> healthy.
	cand := Candidate{
		BackendFamily:   "aistudio",
		ChannelID:       "ais-1",
		KeyID:           "k-real",
		AIStudioChannel: &cfg.Upstreams.AIStudio[0],
		AIStudioKey:     &cfg.Upstreams.AIStudio[0].Keys[0],
	}
	s.ReportProbeSuccess(cand, "Verified (42 ms · 10 models)")
	snap = s.HealthSnapshot(cfg)
	for _, st := range snap {
		if st.UniqueKey == cand.UniqueKey() && st.State != "healthy" {
			t.Fatalf("expected healthy after ReportProbeSuccess, got %q", st.State)
		}
	}

	// Rotating the API key resets verification state back to unverified.
	cfg.Upstreams.AIStudio[0].Keys[0].APIKey = "AIzaSyRotatedKey99999"
	snap = s.HealthSnapshot(cfg)
	for _, st := range snap {
		if st.UniqueKey == cand.UniqueKey() && st.State != "unverified" {
			t.Fatalf("expected unverified after key rotation, got %q", st.State)
		}
	}

	// Failed probe marks key invalid; ResetDeadKeys clears invalid state.
	s.ReportProbeFailure(cand, "HTTP 401 unauthorized")
	snap = s.HealthSnapshot(cfg)
	for _, st := range snap {
		if st.UniqueKey == cand.UniqueKey() && st.State != "invalid" {
			t.Fatalf("expected invalid after ReportProbeFailure, got %q", st.State)
		}
	}
	s.ResetDeadKeys()
	snap = s.HealthSnapshot(cfg)
	for _, st := range snap {
		if st.UniqueKey == cand.UniqueKey() && st.State != "unverified" {
			t.Fatalf("expected unverified after ResetDeadKeys, got %q", st.State)
		}
	}
}

func TestSchedulerResetKeyClearsOnlyTarget(t *testing.T) {
	cfg := &config.Config{
		Upstreams: config.UpstreamsConfig{
			AIStudio: []config.AIStudioChannel{
				{
					ID:      "ais-pool",
					Enabled: true,
					Keys: []config.AIStudioKey{
						{ID: "k-dead", APIKey: "AIzaSyDeadKey111111", Enabled: true},
						{ID: "k-rpm", APIKey: "AIzaSyRpmKey222222", Enabled: true},
						{ID: "k-rpd", APIKey: "AIzaSyRpdKey333333", Enabled: true},
					},
				},
			},
		},
	}

	s := New()
	fixedNow := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	s.nowFunc = func() time.Time { return fixedNow }

	ch := &cfg.Upstreams.AIStudio[0]
	cDead := Candidate{BackendFamily: "aistudio", ChannelID: ch.ID, KeyID: "k-dead", AIStudioChannel: ch, AIStudioKey: &ch.Keys[0]}
	cRPM := Candidate{BackendFamily: "aistudio", ChannelID: ch.ID, KeyID: "k-rpm", AIStudioChannel: ch, AIStudioKey: &ch.Keys[1]}
	cRPD := Candidate{BackendFamily: "aistudio", ChannelID: ch.ID, KeyID: "k-rpd", AIStudioChannel: ch, AIStudioKey: &ch.Keys[2]}

	s.ReportFailure(cDead, http.StatusForbidden, nil, []byte("forbidden"))
	s.ReportFailure(cRPM, http.StatusTooManyRequests, nil, []byte("rate limit per minute"))
	s.ReportFailure(cRPD, http.StatusTooManyRequests, nil, []byte("GenerateRequestsPerDayPerProjectPerModel"))

	// Resetting a missing key returns false.
	if s.ResetKey("aistudio:ais-pool:nonexistent") {
		t.Fatalf("expected ResetKey to return false for unknown key")
	}

	// Reset only the RPM-cooled key; dead and rpd_sleep keys must remain untouched.
	if !s.ResetKey(cRPM.UniqueKey()) {
		t.Fatalf("expected ResetKey to return true for %s", cRPM.UniqueKey())
	}

	snap := s.HealthSnapshot(cfg)
	byKey := make(map[string]KeyHealthStatus, len(snap))
	for _, st := range snap {
		byKey[st.UniqueKey] = st
	}
	if byKey[cRPM.UniqueKey()].State != "unverified" || byKey[cRPM.UniqueKey()].ErrorStreak != 0 {
		t.Fatalf("expected k-rpm reset to unverified with 0 streak, got %+v", byKey[cRPM.UniqueKey()])
	}
	if byKey[cDead.UniqueKey()].State != "dead" || byKey[cDead.UniqueKey()].ErrorStreak != 1 {
		t.Fatalf("expected k-dead to remain dead, got %+v", byKey[cDead.UniqueKey()])
	}
	if byKey[cRPD.UniqueKey()].State != "rpd_sleep" || byKey[cRPD.UniqueKey()].ErrorStreak != 1 {
		t.Fatalf("expected k-rpd to remain rpd_sleep, got %+v", byKey[cRPD.UniqueKey()])
	}

	// Reset only the dead key; rpd_sleep must still remain untouched.
	if !s.ResetKey(cDead.UniqueKey()) {
		t.Fatalf("expected ResetKey to return true for %s", cDead.UniqueKey())
	}
	snap = s.HealthSnapshot(cfg)
	for _, st := range snap {
		byKey[st.UniqueKey] = st
	}
	if byKey[cDead.UniqueKey()].State != "unverified" {
		t.Fatalf("expected k-dead reset to unverified, got %+v", byKey[cDead.UniqueKey()])
	}
	if byKey[cRPD.UniqueKey()].State != "rpd_sleep" {
		t.Fatalf("expected k-rpd still rpd_sleep, got %+v", byKey[cRPD.UniqueKey()])
	}
}
