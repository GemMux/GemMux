// Package scheduler implements GemMux's passive-sensing multi-tier key pool
// scheduler with RPM vs Pacific-Midnight RPD cooldown classification,
// pre-first-byte retry support, and strict stateful/thoughtSignature isolation.
package scheduler

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"os"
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

// CredentialFingerprint returns a non-reversible digest of the candidate's
// credential and routing configuration so verification state resets automatically
// if a key or credential file is rotated.
func (c Candidate) CredentialFingerprint() string {
	h := sha256.New()
	switch c.BackendFamily {
	case "aistudio":
		var baseURL, proxyURL, apiKey string
		if c.AIStudioChannel != nil {
			baseURL = strings.TrimRight(strings.TrimSpace(c.AIStudioChannel.BaseURL), "/")
			if baseURL == "" {
				baseURL = "https://generativelanguage.googleapis.com"
			}
			proxyURL = strings.TrimSpace(c.AIStudioChannel.ProxyURL)
		}
		if c.AIStudioKey != nil {
			apiKey = strings.TrimSpace(c.AIStudioKey.APIKey)
		}
		_, _ = h.Write([]byte("aistudio|" + baseURL + "|" + proxyURL + "|" + apiKey))
	case "vertex":
		var authType, projectID, loc, credsFile, credsJSON, expressKey, proxyURL string
		if c.VertexChannel != nil {
			authType = strings.ToLower(strings.TrimSpace(c.VertexChannel.AuthType))
			if authType == "" {
				switch {
				case c.VertexChannel.ExpressAPIKey != "":
					authType = "express"
				case c.VertexChannel.CredentialsJSON != "" || c.VertexChannel.CredentialsFile != "":
					authType = "service_account"
				default:
					authType = "adc"
				}
			}
			projectID = strings.TrimSpace(c.VertexChannel.ProjectID)
			loc = strings.TrimSpace(c.VertexChannel.DefaultLocation)
			if loc == "" {
				loc = "global"
			}
			credsFile = strings.TrimSpace(c.VertexChannel.CredentialsFile)
			credsJSON = strings.TrimSpace(c.VertexChannel.CredentialsJSON)
			expressKey = strings.TrimSpace(c.VertexChannel.ExpressAPIKey)
			proxyURL = strings.TrimSpace(c.VertexChannel.ProxyURL)
		}
		_, _ = h.Write([]byte("vertex|" + authType + "|" + projectID + "|" + loc + "|" + credsFile + "|" + credsJSON + "|" + expressKey + "|" + proxyURL))
	default:
		_, _ = h.Write([]byte(c.UniqueKey()))
	}
	return hex.EncodeToString(h.Sum(nil))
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

// KeyHealthStatus reports passive and live-probe health telemetry for the Admin Console.
type KeyHealthStatus struct {
	UniqueKey     string     `json:"unique_key"`
	BackendFamily string     `json:"backend_family"`
	ChannelID     string     `json:"channel_id"`
	KeyID         string     `json:"key_id"`
	State         string     `json:"state"` // healthy | unverified | invalid | rpm_cooldown | rpd_sleep | dead
	Reason        string     `json:"reason,omitempty"`
	CooldownUntil *time.Time `json:"cooldown_until,omitempty"`
	ErrorStreak   int        `json:"error_streak"`
}

type healthRecord struct {
	state         string
	reason        string
	cooldownUntil time.Time
	errorStreak   int
	fingerprint   string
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

// ResetDeadKeys clears dead and invalid key markers after a config.yaml reload (admin may have fixed keys).
func (s *Scheduler) ResetDeadKeys() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, h := range s.health {
		if h.state == "dead" || h.state == "invalid" {
			delete(s.health, k)
		}
	}
}

// ResetKey removes a single credential's health/cooldown record so it can be scheduled immediately.
func (s *Scheduler) ResetKey(uniqueKey string) bool {
	key := strings.TrimSpace(uniqueKey)
	if key == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.health[key]; !ok {
		return false
	}
	delete(s.health, key)
	return true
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
	if h.state == "healthy" || h.state == "unverified" {
		s.mu.RUnlock()
		return true
	}
	healthy := !h.cooldownUntil.IsZero() && now.After(h.cooldownUntil)
	s.mu.RUnlock()
	return healthy
}

// ReportSuccess marks the candidate as verified healthy and clears any error streak.
func (s *Scheduler) ReportSuccess(cand Candidate) {
	uKey := cand.UniqueKey()
	fp := cand.CredentialFingerprint()

	// Fast-path RLock check avoids exclusive write-lock contention on steady-state traffic.
	s.mu.RLock()
	if cur, ok := s.health[uKey]; ok && cur.state == "healthy" && cur.fingerprint == fp && cur.errorStreak == 0 {
		s.mu.RUnlock()
		return
	}
	s.mu.RUnlock()

	s.mu.Lock()
	s.health[uKey] = &healthRecord{
		state:       "healthy",
		fingerprint: fp,
	}
	s.mu.Unlock()
}

// ReportProbeSuccess records a passing live credential probe for the candidate.
func (s *Scheduler) ReportProbeSuccess(cand Candidate, detail string) {
	uKey := cand.UniqueKey()
	fp := cand.CredentialFingerprint()
	s.mu.Lock()
	s.health[uKey] = &healthRecord{
		state:       "healthy",
		reason:      strings.TrimSpace(detail),
		fingerprint: fp,
	}
	s.mu.Unlock()
}

// ReportProbeFailure records a failed live credential probe, marking the candidate invalid.
func (s *Scheduler) ReportProbeFailure(cand Candidate, reason string) {
	now := s.nowFunc()
	uKey := cand.UniqueKey()
	fp := cand.CredentialFingerprint()
	s.mu.Lock()
	prevStreak := 0
	if prev, ok := s.health[uKey]; ok {
		prevStreak = prev.errorStreak
	}
	s.health[uKey] = &healthRecord{
		state:         "invalid",
		reason:        strings.TrimSpace(reason),
		cooldownUntil: now.Add(10 * time.Minute),
		errorStreak:   prevStreak + 1,
		fingerprint:   fp,
	}
	s.mu.Unlock()
}

// ReportFailure passively classifies upstream failures (RPM burst vs Pacific-Midnight RPD
// exhaustion vs invalid credentials) without issuing any active probe requests.
func (s *Scheduler) ReportFailure(cand Candidate, statusCode int, headers http.Header, body []byte) {
	now := s.nowFunc()
	uKey := cand.UniqueKey()
	fp := cand.CredentialFingerprint()

	s.mu.Lock()
	defer s.mu.Unlock()

	h, ok := s.health[uKey]
	if !ok {
		h = &healthRecord{}
		s.health[uKey] = h
	}
	h.errorStreak++
	h.fingerprint = fp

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

func staticInvalidReason(c Candidate) string {
	switch c.BackendFamily {
	case "aistudio":
		if c.AIStudioKey != nil && config.IsPlaceholderSecret(c.AIStudioKey.APIKey) {
			return "placeholder API key"
		}
	case "vertex":
		if c.VertexChannel != nil {
			authType := strings.ToLower(strings.TrimSpace(c.VertexChannel.AuthType))
			if authType == "express" && config.IsPlaceholderSecret(c.VertexChannel.ExpressAPIKey) {
				return "placeholder express API key"
			}
			if authType == "service_account" &&
				strings.TrimSpace(c.VertexChannel.CredentialsJSON) == "" &&
				strings.TrimSpace(c.VertexChannel.CredentialsFile) != "" {
				info, err := os.Stat(c.VertexChannel.CredentialsFile)
				if err != nil || info.IsDir() {
					return "credentials_file not found on disk"
				}
			}
		}
	}
	return ""
}

// HealthSnapshot returns the live status of every configured credential for the WebUI.
// Enabled credentials start as "unverified" until a probe or live request succeeds,
// and placeholder or broken credentials are reported as "invalid".
func (s *Scheduler) HealthSnapshot(cfg *config.Config) []KeyHealthStatus {
	now := s.nowFunc()
	all := s.buildCandidates(cfg, SelectConstraints{})

	// Pre-compute static validation (including os.Stat on Vertex credential files) and
	// credential fingerprints outside s.mu.RLock so disk I/O never blocks hot-path scheduling.
	type preparedCand struct {
		cand          Candidate
		uKey          string
		fp            string
		invalidReason string
	}
	prepared := make([]preparedCand, len(all))
	for i, c := range all {
		prepared[i] = preparedCand{
			cand:          c,
			uKey:          c.UniqueKey(),
			fp:            c.CredentialFingerprint(),
			invalidReason: staticInvalidReason(c),
		}
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]KeyHealthStatus, 0, len(prepared))
	for _, p := range prepared {
		c := p.cand
		st := KeyHealthStatus{
			UniqueKey:     p.uKey,
			BackendFamily: c.BackendFamily,
			ChannelID:     c.ChannelID,
			KeyID:         c.KeyID,
			State:         "unverified",
			Reason:        "Not yet tested",
		}
		if p.invalidReason != "" {
			st.State = "invalid"
			st.Reason = p.invalidReason
			out = append(out, st)
			continue
		}
		if h, ok := s.health[p.uKey]; ok && (h.fingerprint == "" || h.fingerprint == p.fp) {
			switch h.state {
			case "healthy":
				st.State = "healthy"
				st.Reason = h.reason
			case "invalid":
				st.State = "invalid"
				st.Reason = h.reason
				st.ErrorStreak = h.errorStreak
				if !h.cooldownUntil.IsZero() && now.Before(h.cooldownUntil) {
					cu := h.cooldownUntil
					st.CooldownUntil = &cu
				}
			default:
				if now.Before(h.cooldownUntil) {
					st.State = h.state
					st.Reason = h.reason
					cu := h.cooldownUntil
					st.CooldownUntil = &cu
					st.ErrorStreak = h.errorStreak
				}
			}
		}
		out = append(out, st)
	}
	return out
}
