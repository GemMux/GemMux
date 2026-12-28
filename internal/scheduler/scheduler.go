// Package scheduler implements GemMux's passive-sensing multi-tier key pool
// scheduler with RPM vs Pacific-Midnight RPD cooldown classification,
// pre-first-byte retry support, and strict stateful/thoughtSignature isolation.
package scheduler

import (
	"bytes"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gemmux/gemmux/internal/config"
	"github.com/gemmux/gemmux-sdk/vertexnorm"
)

var (
	// ErrNoAvailableCandidate is returned when all compatible upstream keys are exhausted or cooled down.
	ErrNoAvailableCandidate = errors.New("no healthy upstream candidate available")
)

// Candidate represents one selectable upstream credential (an AI Studio key or Vertex channel).
type Candidate struct {
	BackendFamily   string // "aistudio" | "vertex"
	ChannelID       string
	ChannelName     string
	KeyID           string
	ProjectID       string
	Priority        int
	Weight          int
	IsFreeTier      bool
	AIStudioChannel *config.AIStudioChannel
	AIStudioKey     *config.AIStudioKey
	VertexChannel   *config.VertexChannel
}

// UniqueKey uniquely identifies a credential in health tracking maps.
func (c Candidate) UniqueKey() string {
	return c.BackendFamily + ":" + c.ChannelID + ":" + c.KeyID
}

// SelectConstraints enforces stateful project affinity and thoughtSignature family locks.
type SelectConstraints struct {
	UpstreamModel        string
	AllowedBackends      []string // From ModelConfig.Backends (optional)
	PinBackendFamily     string   // Mandatory when thoughtSignature is present (forbids AI Studio <-> Vertex)
	PinProjectID         string   // Mandatory for previous_interaction_id / stateful resource IDs
	PinChannelID         string   // Optional preferred/pinned channel (e.g. token.pinned_upstream or affinity)
	RequireAllowUnlisted bool     // True when model was admitted via AI Studio allow_unlisted_models
	Exclude              map[string]bool
}

// KeyHealthStatus reports passive health telemetry for the Admin Console.
type KeyHealthStatus struct {
	UniqueKey     string     `json:"unique_key"`
	BackendFamily string     `json:"backend_family"`
	ChannelID     string     `json:"channel_id"`
	KeyID         string     `json:"key_id"`
	State         string     `json:"state"` // healthy | rpm_cooldown | rpd_sleep | dead
	Reason        string     `json:"reason,omitempty"`
	CooldownUntil *time.Time `json:"cooldown_until,omitempty"`
	ErrorStreak   int        `json:"error_streak"`
}

type healthRecord struct {
	state         string
	reason        string
	cooldownUntil time.Time
	errorStreak   int
}

// Scheduler manages passive health state and priority-tiered selection across upstreams.
type Scheduler struct {
	mu      sync.RWMutex
	health  map[string]*healthRecord
	rrCount atomic.Uint64
	nowFunc func() time.Time
	ptLoc   *time.Location
}

// New creates a new passive scheduler.
func New() *Scheduler {
	loc, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		loc = time.FixedZone("PT", -8*3600)
	}
	return &Scheduler{
		health:  make(map[string]*healthRecord),
		nowFunc: func() time.Time { return time.Now().UTC() },
		ptLoc:   loc,
	}
}

// ResetDeadKeys clears dead-key markers after a config.yaml reload (admin may have fixed keys).
func (s *Scheduler) ResetDeadKeys() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, h := range s.health {
		if h.state == "dead" {
			delete(s.health, k)
		}
	}
}

// Select chooses the best healthy upstream candidate satisfying all isolation constraints.
func (s *Scheduler) Select(cfg *config.Config, c SelectConstraints) (Candidate, error) {
	candidates := s.buildCandidates(cfg, c)
	if len(candidates) == 0 {
		return Candidate{}, ErrNoAvailableCandidate
	}

	now := s.nowFunc()

	// Group healthy candidates by lowest Priority tier first.
	sort.SliceStable(candidates, func(i, j int) bool {
		return candidates[i].Priority < candidates[j].Priority
	})

	var bestTier []Candidate
	bestPriority := 0
	haveTier := false

	for _, cand := range candidates {
		if c.Exclude != nil && c.Exclude[cand.UniqueKey()] {
			continue
		}
		if !s.isHealthy(cand.UniqueKey(), now) {
			continue
		}
		if !haveTier {
			bestPriority = cand.Priority
			haveTier = true
		}
		if cand.Priority > bestPriority {
			break
		}
		// Weighted expansion inside the winning priority tier.
		w := cand.Weight
		if w <= 0 {
			w = 1
		}
		if w > 10 {
			w = 10
		}
		for k := 0; k < w; k++ {
			bestTier = append(bestTier, cand)
		}
	}

	if len(bestTier) == 0 {
		return Candidate{}, ErrNoAvailableCandidate
	}

	idx := s.rrCount.Add(1) - 1
	return bestTier[idx%uint64(len(bestTier))], nil
}

func (s *Scheduler) buildCandidates(cfg *config.Config, c SelectConstraints) []Candidate {
	var out []Candidate

	allowBackend := func(family string) bool {
		if c.PinBackendFamily != "" && !strings.EqualFold(c.PinBackendFamily, family) {
			return false
		}
		if len(c.AllowedBackends) == 0 {
			return true
		}
		for _, b := range c.AllowedBackends {
			if strings.EqualFold(b, family) {
				return true
			}
		}
		return false
	}

	modelAllowedOnChannel := func(chModels []string) bool {
		if len(chModels) == 0 || c.UpstreamModel == "" {
			return true
		}
		for _, m := range chModels {
			if m == "*" || strings.EqualFold(m, c.UpstreamModel) {
				return true
			}
			if strings.HasSuffix(m, "*") && strings.HasPrefix(strings.ToLower(c.UpstreamModel), strings.ToLower(strings.TrimSuffix(m, "*"))) {
				return true
			}
		}
		return false
	}

	if allowBackend("aistudio") {
		for i := range cfg.Upstreams.AIStudio {
			ch := &cfg.Upstreams.AIStudio[i]
			if !ch.Enabled || !modelAllowedOnChannel(ch.Models) {
				continue
			}
			if c.RequireAllowUnlisted && !ch.AllowUnlistedModels {
				continue
			}
			if c.PinChannelID != "" && ch.ID != c.PinChannelID {
				continue
			}
			for j := range ch.Keys {
				k := &ch.Keys[j]
				if !k.Enabled || strings.TrimSpace(k.APIKey) == "" {
					continue
				}
				if c.PinProjectID != "" && k.ProjectID != c.PinProjectID {
					continue
				}
				out = append(out, Candidate{
					BackendFamily:   "aistudio",
					ChannelID:       ch.ID,
					ChannelName:     ch.Name,
					KeyID:           k.ID,
					ProjectID:       k.ProjectID,
					Priority:        ch.Priority,
					Weight:          ch.Weight,
					IsFreeTier:      strings.EqualFold(k.Tier, "free"),
					AIStudioChannel: ch,
					AIStudioKey:     k,
				})
			}
		}
	}

	if allowBackend("vertex") && !c.RequireAllowUnlisted && !vertexnorm.IsDecisionV1Model(c.UpstreamModel) {
		for i := range cfg.Upstreams.Vertex {
			ch := &cfg.Upstreams.Vertex[i]
			if !ch.Enabled || !modelAllowedOnChannel(ch.Models) {
				continue
			}
			if c.PinChannelID != "" && ch.ID != c.PinChannelID {
				continue
			}
			if c.PinProjectID != "" && ch.ProjectID != c.PinProjectID {
				continue
			}
			out = append(out, Candidate{
				BackendFamily: "vertex",
				ChannelID:     ch.ID,
				ChannelName:   ch.Name,
				KeyID:         "vertex-default",
				ProjectID:     ch.ProjectID,
				Priority:      ch.Priority,
				Weight:        ch.Weight,
				IsFreeTier:    false,
				VertexChannel: ch,
			})
		}
	}

	return out
}

func (s *Scheduler) isHealthy(uniqueKey string, now time.Time) bool {
	s.mu.RLock()
	h, ok := s.health[uniqueKey]
	if !ok {
		s.mu.RUnlock()
		return true
	}
	healthy := now.After(h.cooldownUntil)
	s.mu.RUnlock()
	return healthy
}

// ReportSuccess clears any error streak for the candidate.
func (s *Scheduler) ReportSuccess(cand Candidate) {
	s.mu.Lock()
	delete(s.health, cand.UniqueKey())
	s.mu.Unlock()
}

// ReportFailure passively classifies upstream failures (RPM burst vs Pacific-Midnight RPD
// exhaustion vs invalid credentials) without issuing any active probe requests.
func (s *Scheduler) ReportFailure(cand Candidate, statusCode int, headers http.Header, body []byte) {
	now := s.nowFunc()
	uKey := cand.UniqueKey()

	s.mu.Lock()
	defer s.mu.Unlock()

	h, ok := s.health[uKey]
	if !ok {
		h = &healthRecord{}
		s.health[uKey] = h
	}
	h.errorStreak++

	// 1. Credential / permission failures -> isolate key.
	if statusCode == http.StatusUnauthorized ||
		statusCode == http.StatusForbidden ||
		(statusCode == http.StatusBadRequest && bytes.Contains(body, []byte("API_KEY_INVALID"))) {
		h.state = "dead"
		h.reason = "invalid or forbidden credentials"
		h.cooldownUntil = now.Add(10 * time.Minute)
		return
	}

	// 2. 429 Quota / Rate Limit -> distinguish RPD (sleep until 00:00 PT) vs RPM/TPM (short backoff).
	if statusCode == http.StatusTooManyRequests {
		if isDailyQuotaExhausted(body) {
			h.state = "rpd_sleep"
			h.reason = "daily RPD quota exhausted (sleeping until 00:00 PT)"
			h.cooldownUntil = s.nextPacificMidnight(now)
			return
		}
		backoff := rpmBackoff(h.errorStreak, headers)
		h.state = "rpm_cooldown"
		h.reason = "RPM/TPM rate limit cooldown"
		h.cooldownUntil = now.Add(backoff)
		return
	}

	// 3. 5xx / transient transport errors -> short exponential backoff.
	backoff := transientBackoff(h.errorStreak)
	h.state = "rpm_cooldown"
	h.reason = "upstream transient error"
	h.cooldownUntil = now.Add(backoff)
}

func isDailyQuotaExhausted(body []byte) bool {
	if len(body) == 0 {
		return false
	}
	lower := strings.ToLower(string(body))
	return strings.Contains(lower, "perday") ||
		strings.Contains(lower, "per_day") ||
		strings.Contains(lower, "requestsperday") ||
		strings.Contains(lower, "daily limit") ||
		strings.Contains(lower, "daily quota")
}

func rpmBackoff(streak int, headers http.Header) time.Duration {
	if headers != nil {
		if ra := strings.TrimSpace(headers.Get("Retry-After")); ra != "" {
			if secs, err := strconv.Atoi(ra); err == nil && secs > 0 {
				d := time.Duration(secs) * time.Second
				if d > 5*time.Minute {
					d = 5 * time.Minute
				}
				return d
			}
		}
	}
	switch streak {
	case 1:
		return 5 * time.Second
	case 2:
		return 15 * time.Second
	case 3:
		return 30 * time.Second
	default:
		return 60 * time.Second
	}
}

func transientBackoff(streak int) time.Duration {
	switch streak {
	case 1:
		return 3 * time.Second
	case 2:
		return 10 * time.Second
	default:
		return 30 * time.Second
	}
}

func (s *Scheduler) nextPacificMidnight(now time.Time) time.Time {
	ptNow := now.In(s.ptLoc)
	nextDay := time.Date(ptNow.Year(), ptNow.Month(), ptNow.Day()+1, 0, 1, 0, 0, s.ptLoc)
	return nextDay.UTC()
}

// HasThoughtSignature performs a fast zero-parse byte scan to detect Gemini/Interactions
// thoughtSignature fields. When true, failover MUST NOT cross AI Studio <-> Vertex AI.
func HasThoughtSignature(raw []byte) bool {
	return bytes.Contains(raw, []byte(`"thoughtSignature"`)) ||
		bytes.Contains(raw, []byte(`"thought_signature"`))
}

// HealthSnapshot returns the live status of every configured credential for the WebUI.
func (s *Scheduler) HealthSnapshot(cfg *config.Config) []KeyHealthStatus {
	now := s.nowFunc()
	all := s.buildCandidates(cfg, SelectConstraints{})

	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]KeyHealthStatus, 0, len(all))
	for _, c := range all {
		uKey := c.UniqueKey()
		st := KeyHealthStatus{
			UniqueKey:     uKey,
			BackendFamily: c.BackendFamily,
			ChannelID:     c.ChannelID,
			KeyID:         c.KeyID,
			State:         "healthy",
		}
		if h, ok := s.health[uKey]; ok && now.Before(h.cooldownUntil) {
			st.State = h.state
			st.Reason = h.reason
			cu := h.cooldownUntil
			st.CooldownUntil = &cu
			st.ErrorStreak = h.errorStreak
		}
		out = append(out, st)
	}
	return out
}
