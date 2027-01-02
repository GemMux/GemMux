// Package ledger implements GemMux's pure-Go SQLite (WAL) usage ledger and
// lock-free (< 1 microsecond) fixed-tier concurrency deposit & hard-spend
// circuit breaker for Vertex AI channels and downstream client tokens.
package ledger

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	_ "modernc.org/sqlite"

	"github.com/gemmux/gemmux/internal/catalog"
	"github.com/gemmux/gemmux/internal/config"
)

var (
	// ErrBudgetExceeded is returned when actual_spent + inflight_deposit + deposit > hard_limit.
	ErrBudgetExceeded = errors.New("hard spend budget exceeded")
	// ErrConcurrencyExceeded is returned when max_concurrency or max_bg_concurrency is reached.
	ErrConcurrencyExceeded = errors.New("max concurrency limit reached")
)

// UsageLogEntry represents one persisted billing/audit row in SQLite.
type UsageLogEntry struct {
	ID               int64     `json:"id"`
	RequestID        string    `json:"request_id"`
	TokenID          string    `json:"token_id"`
	ChannelID        string    `json:"channel_id"`
	BackendFamily    string    `json:"backend_family"`
	Model            string    `json:"model"`
	ServiceTier      string    `json:"service_tier"`
	PromptTokens     int64     `json:"prompt_tokens"`
	CachedTokens     int64     `json:"cached_tokens"`
	CacheWriteTokens int64     `json:"cache_write_tokens"`
	OutputTokens     int64     `json:"output_tokens"`
	ThinkingTokens   int64     `json:"thinking_tokens"`
	GroundingQueries int64     `json:"grounding_queries"`
	LiveAudioSeconds float64   `json:"live_audio_seconds"`
	LiveVideoSeconds float64   `json:"live_video_seconds"`
	CostMicroUSD     int64     `json:"cost_micro_usd"`
	StatusCode       int       `json:"status_code"`
	LatencyMS        int64     `json:"latency_ms"`
	CreatedAt        time.Time `json:"created_at"`
}

// ScopeStats exposes real-time lock-free counters for the Admin Dashboard.
type ScopeStats struct {
	ScopeType             string  `json:"scope_type"` // channel | token
	ScopeID               string  `json:"scope_id"`
	DailySpentUSD         float64 `json:"daily_spent_usd"`
	MonthlySpentUSD       float64 `json:"monthly_spent_usd"`
	TotalSpentUSD         float64 `json:"total_spent_usd"`
	InflightDepositUSD    float64 `json:"inflight_deposit_usd"`
	InflightConcurrency   int64   `json:"inflight_concurrency"`
	InflightBGConcurrency int64   `json:"inflight_bg_concurrency"`
}

type scopeCounters struct {
	mu               sync.Mutex // Protects period rollover & composite budget check (sub-microsecond uncontended)
	dayKey           string
	monthKey         string
	dailySpent       int64
	monthlySpent     int64
	totalSpent       int64
	inflightDeposit  int64
	inflightCount    int64
	inflightBGCount  int64
	alertedThreshold map[string]bool // "day:2026-12-28:80" -> sent
}

// Lease represents an active per-request concurrency + fixed deposit reservation.
type Lease struct {
	ledger          *Ledger
	tokenID         string
	channelID       string
	depositMicroUSD int64
	isBackground    bool
	tokenBudget     config.BudgetConfig
	channelBudget   config.BudgetConfig
	released        atomic.Bool
	bgBound         atomic.Bool
}

// BudgetResolver looks up the current live TokenBudget and ChannelBudget for a
// token ID and channel ID so background settlements after restarts or on other
// cluster replicas still evaluate current budget alert webhooks and limits.
type BudgetResolver func(tokenID, channelID string) (tokenBudget, channelBudget config.BudgetConfig)

// BudgetResolverFromConfig builds a BudgetResolver backed by a live config getter
// (such as (*config.Manager).Get).
func BudgetResolverFromConfig(getCfg func() *config.Config) BudgetResolver {
	return func(tokenID, channelID string) (config.BudgetConfig, config.BudgetConfig) {
		var tb, cb config.BudgetConfig
		if getCfg == nil {
			return tb, cb
		}
		cfg := getCfg()
		if cfg == nil {
			return tb, cb
		}
		if tokenID != "" {
			for i := range cfg.Tokens {
				if cfg.Tokens[i].ID == tokenID {
					tb = cfg.Tokens[i].Budget
					break
				}
			}
		}
		if channelID != "" {
			found := false
			for i := range cfg.Upstreams.AIStudio {
				if cfg.Upstreams.AIStudio[i].ID == channelID {
					cb = cfg.Upstreams.AIStudio[i].Budget
					found = true
					break
				}
			}
			if !found {
				for i := range cfg.Upstreams.Vertex {
					if cfg.Upstreams.Vertex[i].ID == channelID {
						cb = cfg.Upstreams.Vertex[i].Budget
						break
					}
				}
			}
		}
		return tb, cb
	}
}

const defaultReaperInterval = 30 * time.Second

// Ledger owns the durable SQL connection (SQLite WAL default or PostgreSQL),
// optional Redis Lua distributed gate, and real-time in-memory spend/deposit counters.
type Ledger struct {
	db             *sql.DB
	dialect        string // sqlite | postgres
	redisGate      *RedisGate
	mu             sync.RWMutex
	scopes         map[string]*scopeCounters
	bgLeases       sync.Map // interactionID -> *bgDepositState
	budgetResolver BudgetResolver
	webhookHTTP    *http.Client
	nowFn          func() time.Time
	reaperMu       sync.Mutex
	reaperCancel   context.CancelFunc
	reaperDone     chan struct{}
}

type bgDepositState struct {
	InteractionID   string
	TokenID         string
	ChannelID       string
	DepositMicroUSD int64
	TokenBudget     config.BudgetConfig
	ChannelBudget   config.BudgetConfig
	ExpiresAt       time.Time
	localReleased   atomic.Bool
}

type bgDepositRecord struct {
	InteractionID   string
	TokenID         string
	ChannelID       string
	DepositMicroUSD int64
	ExpiresAt       time.Time
}

// Open initializes the default local SQLite WAL ledger.
func Open(sqlitePath string) (*Ledger, error) {
	return OpenWithStorage(context.Background(), sqlitePath, config.StorageConfig{Driver: "sqlite"})
}

// OpenWithStorage initializes either local SQLite WAL (default) or PostgreSQL (pgx/v5)
// durable storage, and optionally attaches a Redis Lua atomic distributed deposit gate.
func OpenWithStorage(ctx context.Context, sqlitePath string, storage config.StorageConfig) (*Ledger, error) {
	dialect := strings.ToLower(strings.TrimSpace(storage.Driver))
	if dialect == "" {
		dialect = "sqlite"
	}

	var db *sql.DB
	var err error
	switch dialect {
	case "sqlite":
		if sqlitePath != ":memory:" {
			if err := os.MkdirAll(filepath.Dir(sqlitePath), 0o755); err != nil {
				return nil, fmt.Errorf("mkdir sqlite dir: %w", err)
			}
		}
		dsn := sqlitePath
		if sqlitePath != ":memory:" {
			dsn = sqlitePath + "?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(5000)"
		}
		db, err = sql.Open("sqlite", dsn)
		if err != nil {
			return nil, fmt.Errorf("open sqlite: %w", err)
		}
		db.SetMaxOpenConns(1) // Pure-Go SQLite serialized writer avoids SQLITE_BUSY contention.
	case "postgres":
		if strings.TrimSpace(storage.PostgresDSN) == "" {
			return nil, fmt.Errorf("postgres storage driver requires storage.postgres_dsn")
		}
		db, err = sql.Open("pgx", storage.PostgresDSN)
		if err != nil {
			return nil, fmt.Errorf("open postgres: %w", err)
		}
		db.SetMaxOpenConns(25)
		db.SetMaxIdleConns(5)
		db.SetConnMaxLifetime(30 * time.Minute)
		pingCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		if err := db.PingContext(pingCtx); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("ping postgres: %w", err)
		}
	default:
		return nil, fmt.Errorf("unsupported storage driver %q", dialect)
	}

	var rg *RedisGate
	if strings.TrimSpace(storage.RedisURL) != "" {
		rg, err = NewRedisGate(ctx, storage.RedisURL, storage.RedisKeyPrefix, storage.RedisLeaseTTLSec)
		if err != nil {
			_ = db.Close()
			return nil, err
		}
	}

	l := &Ledger{
		db:          db,
		dialect:     dialect,
		redisGate:   rg,
		scopes:      make(map[string]*scopeCounters),
		webhookHTTP: &http.Client{Timeout: 8 * time.Second},
		nowFn:       func() time.Time { return time.Now().UTC() },
	}
	if err := l.migrate(); err != nil {
		_ = l.Close()
		return nil, err
	}
	if err := l.preloadCounters(); err != nil {
		_ = l.Close()
		return nil, err
	}
	l.startReaper(defaultReaperInterval)
	return l, nil
}

// Dialect returns the active SQL dialect ("sqlite" or "postgres").
func (l *Ledger) Dialect() string {
	if l == nil || l.dialect == "" {
		return "sqlite"
	}
	return l.dialect
}

// HasRedisGate reports whether distributed Redis Lua atomic gating is active.
func (l *Ledger) HasRedisGate() bool {
	return l != nil && l.redisGate != nil
}

func (l *Ledger) q(query string) string {
	if l.dialect != "postgres" {
		return query
	}
	return RebindPostgres(query)
}

// RebindPostgres converts standard '?' positional placeholders to PostgreSQL '$1, $2, ...'.
func RebindPostgres(query string) string {
	var b strings.Builder
	b.Grow(len(query) + 16)
	idx := 1
	for i := 0; i < len(query); i++ {
		if query[i] == '?' {
			b.WriteByte('$')
			b.WriteString(strconv.Itoa(idx))
			idx++
		} else {
			b.WriteByte(query[i])
		}
	}
	return b.String()
}

// DB exposes the shared SQL handle so internal/affinity & internal/files can share it.
func (l *Ledger) DB() *sql.DB {
	return l.db
}

// SetBudgetResolver registers a live configuration lookup used when settling
// background jobs (e.g. after server restarts or cross-replica completions).
func (l *Ledger) SetBudgetResolver(fn BudgetResolver) {
	if l == nil {
		return
	}
	l.mu.Lock()
	l.budgetResolver = fn
	l.mu.Unlock()
}

func (l *Ledger) now() time.Time {
	if l != nil && l.nowFn != nil {
		return l.nowFn().UTC()
	}
	return time.Now().UTC()
}

func (l *Ledger) startReaper(interval time.Duration) {
	if l == nil || interval <= 0 {
		return
	}
	l.stopReaper()
	l.reaperMu.Lock()
	reapCtx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	l.reaperCancel = cancel
	l.reaperDone = done
	l.reaperMu.Unlock()

	go func() {
		defer close(done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-reapCtx.Done():
				return
			case <-ticker.C:
				l.reapExpiredBackgroundDeposits(l.now())
			}
		}
	}()
}

func (l *Ledger) stopReaper() {
	if l == nil {
		return
	}
	l.reaperMu.Lock()
	cancel := l.reaperCancel
	done := l.reaperDone
	l.reaperCancel = nil
	l.reaperDone = nil
	l.reaperMu.Unlock()

	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}

// Close stops the background deposit reaper and closes the underlying SQL database and optional Redis gate.
func (l *Ledger) Close() error {
	if l == nil {
		return nil
	}
	l.stopReaper()
	var firstErr error
	if l.redisGate != nil {
		if err := l.redisGate.Close(); err != nil {
			firstErr = err
		}
	}
	if l.db != nil {
		if err := l.db.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (l *Ledger) migrate() error {
	idCol := "id INTEGER PRIMARY KEY AUTOINCREMENT"
	realCol := "REAL"
	intCol := "INTEGER"
	if l.dialect == "postgres" {
		idCol = "id BIGSERIAL PRIMARY KEY"
		realCol = "DOUBLE PRECISION"
		intCol = "BIGINT"
	}
	stmts := []string{
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS usage_logs (
	%s,
	request_id TEXT NOT NULL,
	token_id TEXT NOT NULL,
	channel_id TEXT NOT NULL,
	backend_family TEXT NOT NULL,
	model TEXT NOT NULL,
	service_tier TEXT NOT NULL DEFAULT 'standard',
	prompt_tokens %s NOT NULL DEFAULT 0,
	cached_tokens %s NOT NULL DEFAULT 0,
	cache_write_tokens %s NOT NULL DEFAULT 0,
	output_tokens %s NOT NULL DEFAULT 0,
	thinking_tokens %s NOT NULL DEFAULT 0,
	grounding_queries %s NOT NULL DEFAULT 0,
	live_audio_seconds %s NOT NULL DEFAULT 0,
	live_video_seconds %s NOT NULL DEFAULT 0,
	cost_micro_usd %s NOT NULL DEFAULT 0,
	status_code INTEGER NOT NULL DEFAULT 200,
	latency_ms %s NOT NULL DEFAULT 0,
	created_at %s NOT NULL
)`, idCol, intCol, intCol, intCol, intCol, intCol, intCol, realCol, realCol, intCol, intCol, intCol),
		`CREATE INDEX IF NOT EXISTS idx_usage_logs_created_at ON usage_logs(created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_usage_logs_channel ON usage_logs(channel_id, created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_usage_logs_token ON usage_logs(token_id, created_at DESC)`,
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS spend_buckets (
	scope_key TEXT NOT NULL,
	period_type TEXT NOT NULL,
	period_key TEXT NOT NULL,
	spent_micro_usd %s NOT NULL DEFAULT 0,
	PRIMARY KEY (scope_key, period_type, period_key)
)`, intCol),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS active_background_deposits (
	interaction_id TEXT PRIMARY KEY,
	token_id TEXT NOT NULL,
	channel_id TEXT NOT NULL,
	deposit_micro_usd %s NOT NULL,
	created_at %s NOT NULL,
	expires_at %s NOT NULL
)`, intCol, intCol, intCol),
		`CREATE INDEX IF NOT EXISTS idx_active_bg_deposits_exp ON active_background_deposits(expires_at)`,
	}
	for _, stmt := range stmts {
		if _, err := l.db.Exec(stmt); err != nil {
			return fmt.Errorf("migrate ledger (%s): %w", l.dialect, err)
		}
	}
	return nil
}

func (l *Ledger) preloadCounters() error {
	now := time.Now().UTC()
	dayKey := now.Format("2006-01-02")
	monthKey := now.Format("2006-01")

	rows, err := l.db.Query(
		l.q(`SELECT scope_key, period_type, period_key, spent_micro_usd FROM spend_buckets
		 WHERE (period_type='total')
		    OR (period_type='monthly' AND period_key=?)
		    OR (period_type='daily' AND period_key=?)`),
		monthKey, dayKey,
	)
	if err != nil {
		return err
	}
	defer rows.Close()

	for rows.Next() {
		var scopeKey, pType, pKey string
		var spent int64
		if err := rows.Scan(&scopeKey, &pType, &pKey, &spent); err != nil {
			return err
		}
		sc := l.getOrCreateScope(scopeKey, now)
		switch pType {
		case "daily":
			sc.dailySpent = spent
		case "monthly":
			sc.monthlySpent = spent
		case "total":
			sc.totalSpent = spent
		}
	}

	// Restore unexpired background job deposits across restarts.
	_, _ = l.db.Exec(l.q(`DELETE FROM active_background_deposits WHERE expires_at < ?`), now.Unix())
	bgRows, err := l.db.Query(`SELECT interaction_id, token_id, channel_id, deposit_micro_usd, expires_at FROM active_background_deposits`)
	if err != nil {
		return err
	}
	defer bgRows.Close()

	for bgRows.Next() {
		var iid, tid, cid string
		var dep, exp int64
		if err := bgRows.Scan(&iid, &tid, &cid, &dep, &exp); err != nil {
			return err
		}
		l.bgLeases.Store(iid, &bgDepositState{
			InteractionID:   iid,
			TokenID:         tid,
			ChannelID:       cid,
			DepositMicroUSD: dep,
			ExpiresAt:       time.Unix(exp, 0).UTC(),
		})
		if tid != "" {
			sc := l.getOrCreateScope(scopeKey("token", tid), now)
			sc.inflightDeposit += dep
			sc.inflightBGCount++
		}
		if cid != "" {
			sc := l.getOrCreateScope(scopeKey("channel", cid), now)
			sc.inflightDeposit += dep
			sc.inflightBGCount++
		}
	}
	return nil
}

func scopeKey(scopeType, id string) string {
	return scopeType + ":" + id
}

func (l *Ledger) getOrCreateScope(key string, now time.Time) *scopeCounters {
	l.mu.RLock()
	sc, ok := l.scopes[key]
	l.mu.RUnlock()
	if ok {
		return sc
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if sc, ok = l.scopes[key]; ok {
		return sc
	}
	sc = &scopeCounters{
		dayKey:           now.Format("2006-01-02"),
		monthKey:         now.Format("2006-01"),
		alertedThreshold: make(map[string]bool),
	}
	l.scopes[key] = sc
	return sc
}

func (sc *scopeCounters) rolloverLocked(now time.Time) {
	dk := now.Format("2006-01-02")
	mk := now.Format("2006-01")
	if sc.dayKey != dk {
		sc.dayKey = dk
		sc.dailySpent = 0
	}
	if sc.monthKey != mk {
		sc.monthKey = mk
		sc.monthlySpent = 0
	}
}

func (sc *scopeCounters) tryReserve(now time.Time, depositMicroUSD int64, isBG bool, budget config.BudgetConfig) error {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	sc.rolloverLocked(now)

	if isBG {
		if budget.MaxBGConcurrency > 0 && sc.inflightBGCount+1 > budget.MaxBGConcurrency {
			return ErrConcurrencyExceeded
		}
	} else {
		if budget.MaxConcurrency > 0 && sc.inflightCount+1 > budget.MaxConcurrency {
			return ErrConcurrencyExceeded
		}
	}

	if budget.DailyUSD > 0 {
		if sc.dailySpent+sc.inflightDeposit+depositMicroUSD > catalog.USDToMicro(budget.DailyUSD) {
			return fmt.Errorf("%w: daily cap $%.2f reached", ErrBudgetExceeded, budget.DailyUSD)
		}
	}
	if budget.MonthlyUSD > 0 {
		if sc.monthlySpent+sc.inflightDeposit+depositMicroUSD > catalog.USDToMicro(budget.MonthlyUSD) {
			return fmt.Errorf("%w: monthly cap $%.2f reached", ErrBudgetExceeded, budget.MonthlyUSD)
		}
	}
	if budget.TotalUSD > 0 {
		if sc.totalSpent+sc.inflightDeposit+depositMicroUSD > catalog.USDToMicro(budget.TotalUSD) {
			return fmt.Errorf("%w: total cap $%.2f reached", ErrBudgetExceeded, budget.TotalUSD)
		}
	}

	sc.inflightDeposit += depositMicroUSD
	if isBG {
		sc.inflightBGCount++
	} else {
		sc.inflightCount++
	}
	return nil
}

func (sc *scopeCounters) releaseAndSettle(now time.Time, releaseDeposit, actualCost int64, isBG, releaseSlot bool) (daily, monthly, total int64, dayKey, monthKey string) {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	sc.rolloverLocked(now)

	if releaseDeposit > 0 {
		sc.inflightDeposit -= releaseDeposit
		if sc.inflightDeposit < 0 {
			sc.inflightDeposit = 0
		}
	}
	if releaseSlot {
		if isBG {
			if sc.inflightBGCount > 0 {
				sc.inflightBGCount--
			}
		} else {
			if sc.inflightCount > 0 {
				sc.inflightCount--
			}
		}
	}
	if actualCost > 0 {
		sc.dailySpent += actualCost
		sc.monthlySpent += actualCost
		sc.totalSpent += actualCost
	}
	return sc.dailySpent, sc.monthlySpent, sc.totalSpent, sc.dayKey, sc.monthKey
}

// Reserve acquires a fixed-tier deposit + concurrency slot across both the downstream
// token and target upstream channel. When a RedisGate is configured, admission is
// coordinated atomically across all cluster replicas via Redis Lua scripts.
func (l *Ledger) Reserve(
	tokenID, channelID string,
	depositMicroUSD int64,
	isBackground bool,
	tokenBudget, channelBudget config.BudgetConfig,
) (*Lease, error) {
	now := l.now()
	lease, err := l.tryReserveOnce(now, tokenID, channelID, depositMicroUSD, isBackground, tokenBudget, channelBudget)
	if err == nil {
		return lease, nil
	}
	if (isBackground && errors.Is(err, ErrConcurrencyExceeded)) || errors.Is(err, ErrBudgetExceeded) {
		if l.reapExpiredBackgroundDeposits(now) > 0 {
			return l.tryReserveOnce(now, tokenID, channelID, depositMicroUSD, isBackground, tokenBudget, channelBudget)
		}
	}
	return nil, err
}

func (l *Ledger) tryReserveOnce(
	now time.Time,
	tokenID, channelID string,
	depositMicroUSD int64,
	isBackground bool,
	tokenBudget, channelBudget config.BudgetConfig,
) (*Lease, error) {
	if l.redisGate != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if tokenID != "" {
			if err := l.redisGate.TryReserve(ctx, scopeKey("token", tokenID), now, depositMicroUSD, isBackground, tokenBudget); err != nil {
				return nil, fmt.Errorf("token %s: %w", tokenID, err)
			}
		}
		if channelID != "" {
			if err := l.redisGate.TryReserve(ctx, scopeKey("channel", channelID), now, depositMicroUSD, isBackground, channelBudget); err != nil {
				if tokenID != "" {
					_, _, _, _ = l.redisGate.ReleaseAndSettle(ctx, scopeKey("token", tokenID), now, depositMicroUSD, 0, isBackground, true)
				}
				return nil, fmt.Errorf("channel %s: %w", channelID, err)
			}
		}
	}

	var tokScope, chScope *scopeCounters
	if tokenID != "" {
		tokScope = l.getOrCreateScope(scopeKey("token", tokenID), now)
		if l.redisGate != nil {
			tokScope.mu.Lock()
			tokScope.rolloverLocked(now)
			tokScope.inflightDeposit += depositMicroUSD
			if isBackground {
				tokScope.inflightBGCount++
			} else {
				tokScope.inflightCount++
			}
			tokScope.mu.Unlock()
		} else if err := tokScope.tryReserve(now, depositMicroUSD, isBackground, tokenBudget); err != nil {
			return nil, fmt.Errorf("token %s: %w", tokenID, err)
		}
	}
	if channelID != "" {
		chScope = l.getOrCreateScope(scopeKey("channel", channelID), now)
		if l.redisGate != nil {
			chScope.mu.Lock()
			chScope.rolloverLocked(now)
			chScope.inflightDeposit += depositMicroUSD
			if isBackground {
				chScope.inflightBGCount++
			} else {
				chScope.inflightCount++
			}
			chScope.mu.Unlock()
		} else if err := chScope.tryReserve(now, depositMicroUSD, isBackground, channelBudget); err != nil {
			if tokScope != nil {
				tokScope.releaseAndSettle(now, depositMicroUSD, 0, isBackground, true)
			}
			return nil, fmt.Errorf("channel %s: %w", channelID, err)
		}
	}

	return &Lease{
		ledger:          l,
		tokenID:         tokenID,
		channelID:       channelID,
		depositMicroUSD: depositMicroUSD,
		isBackground:    isBackground,
		tokenBudget:     tokenBudget,
		channelBudget:   channelBudget,
	}, nil
}

// Release releases the held deposit and concurrency slot without recording any spend.
// Safe to call multiple times (e.g. via defer); becomes a no-op once settled or bound to a background job.
func (ls *Lease) Release() {
	if ls == nil || ls.bgBound.Load() || !ls.released.CompareAndSwap(false, true) {
		return
	}
	now := time.Now().UTC()
	if ls.ledger.redisGate != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if ls.tokenID != "" {
			_, _, _, _ = ls.ledger.redisGate.ReleaseAndSettle(ctx, scopeKey("token", ls.tokenID), now, ls.depositMicroUSD, 0, ls.isBackground, true)
		}
		if ls.channelID != "" {
			_, _, _, _ = ls.ledger.redisGate.ReleaseAndSettle(ctx, scopeKey("channel", ls.channelID), now, ls.depositMicroUSD, 0, ls.isBackground, true)
		}
	}
	if ls.tokenID != "" {
		sc := ls.ledger.getOrCreateScope(scopeKey("token", ls.tokenID), now)
		sc.releaseAndSettle(now, ls.depositMicroUSD, 0, ls.isBackground, true)
	}
	if ls.channelID != "" {
		sc := ls.ledger.getOrCreateScope(scopeKey("channel", ls.channelID), now)
		sc.releaseAndSettle(now, ls.depositMicroUSD, 0, ls.isBackground, true)
	}
}

// Settle releases the fixed deposit, records actual settled cost, persists SQLite logs,
// and triggers threshold webhooks if crossed.
func (ls *Lease) Settle(entry UsageLogEntry) {
	if ls == nil || !ls.released.CompareAndSwap(false, true) {
		return
	}
	ls.ledger.settleInternal(
		ls.tokenID, ls.channelID,
		ls.depositMicroUSD, ls.isBackground, true, true,
		ls.tokenBudget, ls.channelBudget,
		entry,
	)
}

// KeepForBackgroundJob promotes an active lease into a durable background deposit that
// remains held across restarts until CompleteBackgroundJob is called on terminal status.
func (ls *Lease) KeepForBackgroundJob(interactionID string, ttl time.Duration) error {
	if ls == nil || interactionID == "" {
		return nil
	}
	if !ls.bgBound.CompareAndSwap(false, true) {
		return nil
	}
	if ttl <= 0 {
		ttl = 2 * time.Hour
	}
	now := ls.ledger.now()
	exp := now.Add(ttl)

	_, err := ls.ledger.db.Exec(
		ls.ledger.q(`INSERT INTO active_background_deposits (interaction_id, token_id, channel_id, deposit_micro_usd, created_at, expires_at)
		 VALUES (?, ?, ?, ?, ?, ?)
		 ON CONFLICT(interaction_id) DO UPDATE SET
		   token_id = excluded.token_id,
		   channel_id = excluded.channel_id,
		   deposit_micro_usd = excluded.deposit_micro_usd,
		   created_at = excluded.created_at,
		   expires_at = excluded.expires_at`),
		interactionID, ls.tokenID, ls.channelID, ls.depositMicroUSD, now.Unix(), exp.Unix(),
	)
	if err != nil {
		ls.bgBound.Store(false)
		return err
	}

	state := &bgDepositState{
		InteractionID:   interactionID,
		TokenID:         ls.tokenID,
		ChannelID:       ls.channelID,
		DepositMicroUSD: ls.depositMicroUSD,
		TokenBudget:     ls.tokenBudget,
		ChannelBudget:   ls.channelBudget,
		ExpiresAt:       exp,
	}
	ls.ledger.bgLeases.Store(interactionID, state)
	return nil
}

// CompleteBackgroundJob releases a held background job deposit and settles real usage cost.
// Ownership is claimed atomically from active_background_deposits so cross-replica polls
// settle exactly once and never double-release when racing with the expiry reaper.
func (l *Ledger) CompleteBackgroundJob(interactionID string, entry UsageLogEntry) bool {
	if l == nil || interactionID == "" {
		return false
	}

	claimed, ok := l.claimBackgroundDepositSQL(interactionID)
	raw, hadLocal := l.bgLeases.LoadAndDelete(interactionID)

	if !ok {
		// Another replica or the reaper already claimed the SQL row.
		// If this replica still had a local in-memory hold, release only local counters once.
		if hadLocal {
			st := raw.(*bgDepositState)
			if st.localReleased.CompareAndSwap(false, true) {
				l.releaseLocalBG(l.now(), st.TokenID, st.ChannelID, st.DepositMicroUSD)
			}
		}
		return false
	}

	var fallbackTokBudget, fallbackChBudget config.BudgetConfig
	releaseLocal := false
	if hadLocal {
		st := raw.(*bgDepositState)
		fallbackTokBudget = st.TokenBudget
		fallbackChBudget = st.ChannelBudget
		releaseLocal = st.localReleased.CompareAndSwap(false, true)
	}

	if entry.TokenID == "" {
		entry.TokenID = claimed.TokenID
	}
	if entry.ChannelID == "" {
		entry.ChannelID = claimed.ChannelID
	}

	tokBudget, chBudget := l.resolveBudgets(claimed.TokenID, claimed.ChannelID, fallbackTokBudget, fallbackChBudget)
	l.settleInternal(
		claimed.TokenID, claimed.ChannelID,
		claimed.DepositMicroUSD, true, releaseLocal, true,
		tokBudget, chBudget,
		entry,
	)
	return true
}

func (l *Ledger) resolveBudgets(tokenID, channelID string, fallbackToken, fallbackChannel config.BudgetConfig) (config.BudgetConfig, config.BudgetConfig) {
	l.mu.RLock()
	resolver := l.budgetResolver
	l.mu.RUnlock()
	if resolver != nil {
		return resolver(tokenID, channelID)
	}
	return fallbackToken, fallbackChannel
}

func (l *Ledger) claimBackgroundDepositSQL(interactionID string) (bgDepositRecord, bool) {
	if l == nil || l.db == nil || interactionID == "" {
		return bgDepositRecord{}, false
	}
	var rec bgDepositRecord
	var exp int64
	err := l.db.QueryRow(
		l.q(`DELETE FROM active_background_deposits
		 WHERE interaction_id = ?
		 RETURNING interaction_id, token_id, channel_id, deposit_micro_usd, expires_at`),
		interactionID,
	).Scan(&rec.InteractionID, &rec.TokenID, &rec.ChannelID, &rec.DepositMicroUSD, &exp)
	if err != nil {
		return bgDepositRecord{}, false
	}
	rec.ExpiresAt = time.Unix(exp, 0).UTC()
	return rec, true
}

func (l *Ledger) claimExpiredBackgroundDepositsSQL(now time.Time) []bgDepositRecord {
	if l == nil || l.db == nil {
		return nil
	}
	rows, err := l.db.Query(
		l.q(`DELETE FROM active_background_deposits
		 WHERE expires_at < ?
		 RETURNING interaction_id, token_id, channel_id, deposit_micro_usd, expires_at`),
		now.Unix(),
	)
	if err != nil {
		return nil
	}
	var out []bgDepositRecord
	for rows.Next() {
		var rec bgDepositRecord
		var exp int64
		if err := rows.Scan(&rec.InteractionID, &rec.TokenID, &rec.ChannelID, &rec.DepositMicroUSD, &exp); err == nil {
			rec.ExpiresAt = time.Unix(exp, 0).UTC()
			out = append(out, rec)
		}
	}
	_ = rows.Close()
	return out
}

func (l *Ledger) releaseLocalBG(now time.Time, tokenID, channelID string, depositMicroUSD int64) {
	if tokenID != "" {
		sc := l.getOrCreateScope(scopeKey("token", tokenID), now)
		sc.releaseAndSettle(now, depositMicroUSD, 0, true, true)
	}
	if channelID != "" {
		sc := l.getOrCreateScope(scopeKey("channel", channelID), now)
		sc.releaseAndSettle(now, depositMicroUSD, 0, true, true)
	}
}

func (l *Ledger) releaseRedisBG(now time.Time, tokenID, channelID string, depositMicroUSD int64) {
	if l.redisGate == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if tokenID != "" {
		_, _, _, _ = l.redisGate.ReleaseAndSettle(ctx, scopeKey("token", tokenID), now, depositMicroUSD, 0, true, true)
	}
	if channelID != "" {
		_, _, _, _ = l.redisGate.ReleaseAndSettle(ctx, scopeKey("channel", channelID), now, depositMicroUSD, 0, true, true)
	}
}

func (l *Ledger) reapExpiredBackgroundDeposits(now time.Time) int {
	if l == nil || l.db == nil {
		return 0
	}
	evicted := 0

	// 1. Check local bgLeases using nanosecond-precision ExpiresAt.
	var expiredLocal []*bgDepositState
	l.bgLeases.Range(func(_, v any) bool {
		st := v.(*bgDepositState)
		if !now.Before(st.ExpiresAt) {
			expiredLocal = append(expiredLocal, st)
		}
		return true
	})
	for _, st := range expiredLocal {
		rec, claimedSQL := l.claimBackgroundDepositSQL(st.InteractionID)
		l.bgLeases.Delete(st.InteractionID)
		releasedLocal := st.localReleased.CompareAndSwap(false, true)
		if releasedLocal {
			l.releaseLocalBG(now, st.TokenID, st.ChannelID, st.DepositMicroUSD)
		}
		if claimedSQL {
			l.releaseRedisBG(now, rec.TokenID, rec.ChannelID, rec.DepositMicroUSD)
		}
		if releasedLocal || claimedSQL {
			evicted++
		}
	}

	// 2. Sweep any expired SQL rows not present in local bgLeases (e.g. other/crashed replicas).
	sqlExpired := l.claimExpiredBackgroundDepositsSQL(now)
	for _, rec := range sqlExpired {
		releasedLocal := false
		if raw, ok := l.bgLeases.LoadAndDelete(rec.InteractionID); ok {
			st := raw.(*bgDepositState)
			releasedLocal = st.localReleased.CompareAndSwap(false, true)
		}
		if releasedLocal {
			l.releaseLocalBG(now, rec.TokenID, rec.ChannelID, rec.DepositMicroUSD)
		}
		l.releaseRedisBG(now, rec.TokenID, rec.ChannelID, rec.DepositMicroUSD)
		evicted++
	}

	return evicted
}

// RecordIncrementalSpend settles already-elapsed consumption (e.g., 15-second Live WS pulse)
// without releasing any concurrency slot, and returns true if the channel or token has now hit its hard cap.
func (l *Ledger) RecordIncrementalSpend(tokenID, channelID string, deltaMicroUSD int64, tokenBudget, channelBudget config.BudgetConfig) bool {
	if deltaMicroUSD <= 0 {
		return false
	}
	now := time.Now().UTC()
	exceeded := false
	if tokenID != "" {
		sc := l.getOrCreateScope(scopeKey("token", tokenID), now)
		d, m, tot, dk, mk := sc.releaseAndSettle(now, 0, deltaMicroUSD, false, false)
		if l.redisGate != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			if rd, rm, rt, err := l.redisGate.ReleaseAndSettle(ctx, scopeKey("token", tokenID), now, 0, deltaMicroUSD, false, false); err == nil {
				d, m, tot = rd, rm, rt
			}
			cancel()
		}
		l.persistBuckets(scopeKey("token", tokenID), dk, mk, d, m, tot)
		l.checkWebhooks(sc, "token", tokenID, d, m, tot, tokenBudget)
		if isOverBudget(d, m, tot, tokenBudget) {
			exceeded = true
		}
	}
	if channelID != "" {
		sc := l.getOrCreateScope(scopeKey("channel", channelID), now)
		d, m, tot, dk, mk := sc.releaseAndSettle(now, 0, deltaMicroUSD, false, false)
		if l.redisGate != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			if rd, rm, rt, err := l.redisGate.ReleaseAndSettle(ctx, scopeKey("channel", channelID), now, 0, deltaMicroUSD, false, false); err == nil {
				d, m, tot = rd, rm, rt
			}
			cancel()
		}
		l.persistBuckets(scopeKey("channel", channelID), dk, mk, d, m, tot)
		l.checkWebhooks(sc, "channel", channelID, d, m, tot, channelBudget)
		if isOverBudget(d, m, tot, channelBudget) {
			exceeded = true
		}
	}
	return exceeded
}

func isOverBudget(daily, monthly, total int64, b config.BudgetConfig) bool {
	if b.DailyUSD > 0 && daily >= catalog.USDToMicro(b.DailyUSD) {
		return true
	}
	if b.MonthlyUSD > 0 && monthly >= catalog.USDToMicro(b.MonthlyUSD) {
		return true
	}
	if b.TotalUSD > 0 && total >= catalog.USDToMicro(b.TotalUSD) {
		return true
	}
	return false
}

func (l *Ledger) settleInternal(
	tokenID, channelID string,
	releaseDeposit int64,
	isBG, releaseLocal, releaseSlot bool,
	tokenBudget, channelBudget config.BudgetConfig,
	entry UsageLogEntry,
) {
	now := l.now()
	if entry.CreatedAt.IsZero() {
		entry.CreatedAt = now
	}
	localDep := releaseDeposit
	localSlot := releaseSlot
	if !releaseLocal {
		localDep = 0
		localSlot = false
	}
	type bucketUpdate struct {
		scopeKey string
		dayKey   string
		monthKey string
		daily    int64
		monthly  int64
		total    int64
	}
	var buckets []bucketUpdate

	if tokenID != "" {
		sc := l.getOrCreateScope(scopeKey("token", tokenID), now)
		d, m, tot, dk, mk := sc.releaseAndSettle(now, localDep, entry.CostMicroUSD, isBG, localSlot)
		if l.redisGate != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			if rd, rm, rt, err := l.redisGate.ReleaseAndSettle(ctx, scopeKey("token", tokenID), now, releaseDeposit, entry.CostMicroUSD, isBG, releaseSlot); err == nil {
				d, m, tot = rd, rm, rt
			}
			cancel()
		}
		buckets = append(buckets, bucketUpdate{scopeKey: scopeKey("token", tokenID), dayKey: dk, monthKey: mk, daily: d, monthly: m, total: tot})
		l.checkWebhooks(sc, "token", tokenID, d, m, tot, tokenBudget)
	}
	if channelID != "" {
		sc := l.getOrCreateScope(scopeKey("channel", channelID), now)
		d, m, tot, dk, mk := sc.releaseAndSettle(now, localDep, entry.CostMicroUSD, isBG, localSlot)
		if l.redisGate != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			if rd, rm, rt, err := l.redisGate.ReleaseAndSettle(ctx, scopeKey("channel", channelID), now, releaseDeposit, entry.CostMicroUSD, isBG, releaseSlot); err == nil {
				d, m, tot = rd, rm, rt
			}
			cancel()
		}
		buckets = append(buckets, bucketUpdate{scopeKey: scopeKey("channel", channelID), dayKey: dk, monthKey: mk, daily: d, monthly: m, total: tot})
		l.checkWebhooks(sc, "channel", channelID, d, m, tot, channelBudget)
	}

	// Batch spend_buckets upserts and usage_logs insert into ONE atomic SQL transaction
	// to cut single-connection SQLite fsyncs by 3x on the settlement path.
	tx, err := l.db.Begin()
	if err != nil {
		return
	}
	bucketQ := l.q(`INSERT INTO spend_buckets (scope_key, period_type, period_key, spent_micro_usd)
	           VALUES (?, ?, ?, ?)
	           ON CONFLICT(scope_key, period_type, period_key) DO UPDATE SET spent_micro_usd = excluded.spent_micro_usd`)
	for _, b := range buckets {
		_, _ = tx.Exec(bucketQ, b.scopeKey, "daily", b.dayKey, b.daily)
		_, _ = tx.Exec(bucketQ, b.scopeKey, "monthly", b.monthKey, b.monthly)
		_, _ = tx.Exec(bucketQ, b.scopeKey, "total", "all", b.total)
	}
	_, _ = tx.Exec(
		l.q(`INSERT INTO usage_logs (
			request_id, token_id, channel_id, backend_family, model, service_tier,
			prompt_tokens, cached_tokens, cache_write_tokens, output_tokens, thinking_tokens,
			grounding_queries, live_audio_seconds, live_video_seconds, cost_micro_usd,
			status_code, latency_ms, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`),
		entry.RequestID, entry.TokenID, entry.ChannelID, entry.BackendFamily, entry.Model, entry.ServiceTier,
		entry.PromptTokens, entry.CachedTokens, entry.CacheWriteTokens, entry.OutputTokens, entry.ThinkingTokens,
		entry.GroundingQueries, entry.LiveAudioSeconds, entry.LiveVideoSeconds, entry.CostMicroUSD,
		entry.StatusCode, entry.LatencyMS, entry.CreatedAt.Unix(),
	)
	_ = tx.Commit()
}

func (l *Ledger) persistBuckets(sKey, dayKey, monthKey string, daily, monthly, total int64) {
	tx, err := l.db.Begin()
	if err != nil {
		return
	}
	q := l.q(`INSERT INTO spend_buckets (scope_key, period_type, period_key, spent_micro_usd)
	           VALUES (?, ?, ?, ?)
	           ON CONFLICT(scope_key, period_type, period_key) DO UPDATE SET spent_micro_usd = excluded.spent_micro_usd`)
	_, _ = tx.Exec(q, sKey, "daily", dayKey, daily)
	_, _ = tx.Exec(q, sKey, "monthly", monthKey, monthly)
	_, _ = tx.Exec(q, sKey, "total", "all", total)
	_ = tx.Commit()
}

func (l *Ledger) checkWebhooks(sc *scopeCounters, scopeType, scopeID string, daily, monthly, total int64, b config.BudgetConfig) {
	if len(b.Webhooks) == 0 {
		return
	}
	type check struct {
		period string
		spent  int64
		limit  float64
	}
	checks := []check{
		{"daily", daily, b.DailyUSD},
		{"monthly", monthly, b.MonthlyUSD},
		{"total", total, b.TotalUSD},
	}
	for _, wh := range b.Webhooks {
		if wh.URL == "" {
			continue
		}
		thresholds := wh.Thresholds
		if len(thresholds) == 0 {
			thresholds = []int{50, 80, 100}
		}
		for _, c := range checks {
			if c.limit <= 0 {
				continue
			}
			pct := int((catalog.MicroToUSD(c.spent) / c.limit) * 100.0)
			for _, th := range thresholds {
				if pct < th {
					continue
				}
				sc.mu.Lock()
				alertKey := fmt.Sprintf("%s:%s:%s:%d:%s", c.period, sc.dayKey, sc.monthKey, th, wh.URL)
				already := sc.alertedThreshold[alertKey]
				if !already {
					sc.alertedThreshold[alertKey] = true
				}
				sc.mu.Unlock()
				if !already {
					go l.sendWebhook(wh, scopeType, scopeID, c.period, catalog.MicroToUSD(c.spent), c.limit, th)
				}
			}
		}
	}
}

func (l *Ledger) sendWebhook(wh config.WebhookTarget, scopeType, scopeID, period string, spent, limit float64, threshold int) {
	text := fmt.Sprintf("[GemMux Budget Alert] %s %q reached %d%% of %s budget ($%.4f / $%.2f)",
		scopeType, scopeID, threshold, period, spent, limit)

	var body map[string]any
	switch wh.Format {
	case "feishu":
		body = map[string]any{
			"msg_type": "text",
			"content":  map[string]any{"text": text},
		}
	case "slack":
		body = map[string]any{"text": text}
	case "telegram":
		body = map[string]any{"text": text}
	default:
		body = map[string]any{
			"event":      "budget_threshold",
			"scope_type": scopeType,
			"scope_id":   scopeID,
			"period":     period,
			"spent_usd":  spent,
			"limit_usd":  limit,
			"threshold":  threshold,
			"message":    text,
			"timestamp":  time.Now().UTC().Format(time.RFC3339),
		}
	}
	raw, _ := json.Marshal(body)
	req, err := http.NewRequest(http.MethodPost, wh.URL, bytes.NewReader(raw))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := l.webhookHTTP.Do(req)
	if err == nil && resp != nil {
		_ = resp.Body.Close()
	}
}

// SnapshotStats returns live spend, deposit, and concurrency stats for all tracked scopes.
func (l *Ledger) SnapshotStats() []ScopeStats {
	now := l.now()
	l.reapExpiredBackgroundDeposits(now)
	l.mu.RLock()
	keys := make([]string, 0, len(l.scopes))
	vals := make([]*scopeCounters, 0, len(l.scopes))
	for k, v := range l.scopes {
		keys = append(keys, k)
		vals = append(vals, v)
	}
	l.mu.RUnlock()

	if l.redisGate != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		stats, err := l.redisGate.SnapshotStats(ctx, now, keys)
		cancel()
		if err == nil {
			return stats
		}
	}

	out := make([]ScopeStats, 0, len(keys))
	for i, k := range keys {
		sc := vals[i]
		sc.mu.Lock()
		sc.rolloverLocked(now)
		sType, sID := splitScopeKey(k)
		out = append(out, ScopeStats{
			ScopeType:             sType,
			ScopeID:               sID,
			DailySpentUSD:         catalog.MicroToUSD(sc.dailySpent),
			MonthlySpentUSD:       catalog.MicroToUSD(sc.monthlySpent),
			TotalSpentUSD:         catalog.MicroToUSD(sc.totalSpent),
			InflightDepositUSD:    catalog.MicroToUSD(sc.inflightDeposit),
			InflightConcurrency:   sc.inflightCount,
			InflightBGConcurrency: sc.inflightBGCount,
		})
		sc.mu.Unlock()
	}
	return out
}

func splitScopeKey(k string) (string, string) {
	for i := 0; i < len(k); i++ {
		if k[i] == ':' {
			return k[:i], k[i+1:]
		}
	}
	return "unknown", k
}

// UsageQuery defines optional server-side filters and cursor pagination for usage_logs.
type UsageQuery struct {
	TokenID    string
	ChannelID  string
	Model      string
	StatusCode int
	RequestID  string
	BeforeID   int64
	Limit      int
}

func escapeLikePattern(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}

// QueryUsage returns usage logs matching optional filters ordered by newest id first,
// along with nextBeforeID (> 0 when more rows exist for cursor pagination).
func (l *Ledger) QueryUsage(q UsageQuery) ([]UsageLogEntry, int64, error) {
	limit := q.Limit
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}

	var where []string
	var args []any

	if v := strings.TrimSpace(q.TokenID); v != "" {
		where = append(where, "token_id = ?")
		args = append(args, v)
	}
	if v := strings.TrimSpace(q.ChannelID); v != "" {
		where = append(where, "channel_id = ?")
		args = append(args, v)
	}
	if v := strings.TrimSpace(q.Model); v != "" {
		where = append(where, "model = ?")
		args = append(args, v)
	}
	if q.StatusCode > 0 {
		where = append(where, "status_code = ?")
		args = append(args, q.StatusCode)
	}
	if v := strings.TrimSpace(q.RequestID); v != "" {
		where = append(where, `request_id LIKE ? ESCAPE '\'`)
		args = append(args, "%"+escapeLikePattern(v)+"%")
	}
	if q.BeforeID > 0 {
		where = append(where, "id < ?")
		args = append(args, q.BeforeID)
	}

	var sb strings.Builder
	sb.WriteString(`SELECT id, request_id, token_id, channel_id, backend_family, model, service_tier,
		        prompt_tokens, cached_tokens, cache_write_tokens, output_tokens, thinking_tokens,
		        grounding_queries, live_audio_seconds, live_video_seconds, cost_micro_usd,
		        status_code, latency_ms, created_at
		 FROM usage_logs`)
	if len(where) > 0 {
		sb.WriteString(" WHERE ")
		sb.WriteString(strings.Join(where, " AND "))
	}
	sb.WriteString(" ORDER BY id DESC LIMIT ?")
	args = append(args, limit+1)

	rows, err := l.db.Query(l.q(sb.String()), args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	out := make([]UsageLogEntry, 0, limit)
	hasMore := false
	for rows.Next() {
		var e UsageLogEntry
		var ts int64
		if err := rows.Scan(
			&e.ID, &e.RequestID, &e.TokenID, &e.ChannelID, &e.BackendFamily, &e.Model, &e.ServiceTier,
			&e.PromptTokens, &e.CachedTokens, &e.CacheWriteTokens, &e.OutputTokens, &e.ThinkingTokens,
			&e.GroundingQueries, &e.LiveAudioSeconds, &e.LiveVideoSeconds, &e.CostMicroUSD,
			&e.StatusCode, &e.LatencyMS, &ts,
		); err != nil {
			return nil, 0, err
		}
		e.CreatedAt = time.Unix(ts, 0).UTC()
		if len(out) == limit {
			hasMore = true
			break
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}

	var nextBeforeID int64
	if hasMore && len(out) > 0 {
		nextBeforeID = out[len(out)-1].ID
	}
	return out, nextBeforeID, nil
}

// RecentUsage returns the latest N usage logs for the Admin Console.
func (l *Ledger) RecentUsage(limit int) ([]UsageLogEntry, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	logs, _, err := l.QueryUsage(UsageQuery{Limit: limit})
	return logs, err
}
