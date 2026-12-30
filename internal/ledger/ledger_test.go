package ledger

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gemmux/gemmux/internal/catalog"
	"github.com/gemmux/gemmux/internal/config"
)

func TestFixedDepositPreventsConcurrentBudgetBreach(t *testing.T) {
	l, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open ledger: %v", err)
	}
	defer l.Close()

	// $1.00 daily cap, $0.25 deposit per Carbon request -> at most 4 concurrent requests allowed.
	chBudget := config.BudgetConfig{
		DailyUSD:       1.00,
		MaxConcurrency: 100,
	}
	deposit := catalog.USDToMicro(0.25)

	var admitted atomic.Int64
	var wg sync.WaitGroup
	leases := make(chan *Lease, 20)

	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ls, err := l.Reserve("tok-1", "vertex-1", deposit, false, config.BudgetConfig{}, chBudget)
			if err == nil {
				admitted.Add(1)
				leases <- ls
			} else if !errors.Is(err, ErrBudgetExceeded) {
				t.Errorf("expected ErrBudgetExceeded, got %v", err)
			}
		}()
	}
	wg.Wait()
	close(leases)

	if admitted.Load() != 4 {
		t.Fatalf("expected exactly 4 concurrent requests admitted under $1.00 cap ($0.25 deposit), got %d", admitted.Load())
	}

	// Settle one request with $0.05 real cost -> frees $0.25 deposit and adds $0.05 actual spend -> $0.20 free, not enough for $0.25.
	first := <-leases
	first.Settle(UsageLogEntry{
		RequestID:     "req-1",
		TokenID:       "tok-1",
		ChannelID:     "vertex-1",
		BackendFamily: "vertex",
		Model:         "gemini-4-carbon",
		CostMicroUSD:  catalog.USDToMicro(0.05),
		StatusCode:    200,
	})
	if _, err := l.Reserve("tok-1", "vertex-1", deposit, false, config.BudgetConfig{}, chBudget); !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("expected budget still exceeded ($0.80 committed + $0.25 > $1.00), got %v", err)
	}

	// Release remaining 3 -> $0.05 actual spend, $0.95 remaining -> new $0.25 deposit succeeds!
	for ls := range leases {
		ls.Release()
	}
	ls2, err := l.Reserve("tok-1", "vertex-1", deposit, false, config.BudgetConfig{}, chBudget)
	if err != nil {
		t.Fatalf("expected reservation to succeed after releases: %v", err)
	}
	ls2.Release()
}

func TestBackgroundDepositPersistsUntilCompletion(t *testing.T) {
	l, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open ledger: %v", err)
	}
	defer l.Close()

	budget := config.BudgetConfig{DailyUSD: 5.00, MaxBGConcurrency: 1}
	ls, err := l.Reserve("tok-1", "vertex-1", catalog.USDToMicro(2.00), true, config.BudgetConfig{}, budget)
	if err != nil {
		t.Fatalf("reserve bg failed: %v", err)
	}
	if err := ls.KeepForBackgroundJob("v1_dr_001", time.Hour); err != nil {
		t.Fatalf("keep bg failed: %v", err)
	}
	// Defer Release must be a no-op once bound to background job.
	ls.Release()

	// Second concurrent background job must be blocked by MaxBGConcurrency=1.
	if _, err := l.Reserve("tok-1", "vertex-1", catalog.USDToMicro(2.00), true, config.BudgetConfig{}, budget); !errors.Is(err, ErrConcurrencyExceeded) {
		t.Fatalf("expected ErrConcurrencyExceeded, got %v", err)
	}

	// Complete job with actual $1.20 cost -> releases slot & deposit.
	ok := l.CompleteBackgroundJob("v1_dr_001", UsageLogEntry{
		RequestID:     "bg-1",
		TokenID:       "tok-1",
		ChannelID:     "vertex-1",
		BackendFamily: "vertex",
		Model:         "deep-research-preview-04-2026",
		CostMicroUSD:  catalog.USDToMicro(1.20),
		StatusCode:    200,
	})
	if !ok {
		t.Fatalf("expected CompleteBackgroundJob=true")
	}

	// Now another background job is admitted.
	ls2, err := l.Reserve("tok-1", "vertex-1", catalog.USDToMicro(2.00), true, config.BudgetConfig{}, budget)
	if err != nil {
		t.Fatalf("expected second bg job admitted after completion, got %v", err)
	}
	ls2.Release()
}

func TestBackgroundDepositRuntimeReaperEviction(t *testing.T) {
	l, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open ledger: %v", err)
	}
	defer l.Close()

	l.startReaper(10 * time.Millisecond)

	budget := config.BudgetConfig{DailyUSD: 10.00, MaxBGConcurrency: 1}
	ls, err := l.Reserve("tok-reap", "vertex-reap", catalog.USDToMicro(2.00), true, budget, budget)
	if err != nil {
		t.Fatalf("reserve bg failed: %v", err)
	}
	if err := ls.KeepForBackgroundJob("v1_dr_reap_1", 30*time.Millisecond); err != nil {
		t.Fatalf("keep bg failed: %v", err)
	}

	readScope := func(key string) (deposit, bgCount int64) {
		l.mu.RLock()
		sc := l.scopes[key]
		l.mu.RUnlock()
		if sc == nil {
			return 0, 0
		}
		sc.mu.Lock()
		defer sc.mu.Unlock()
		return sc.inflightDeposit, sc.inflightBGCount
	}

	// Wait for the background reaper goroutine to evict the expired hold without calling Reserve or SnapshotStats.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		td, tb := readScope("token:tok-reap")
		cd, cb := readScope("channel:vertex-reap")
		if td == 0 && tb == 0 && cd == 0 && cb == 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	if td, tb := readScope("token:tok-reap"); td != 0 || tb != 0 {
		t.Fatalf("expected token inflight restored to (0,0) by reaper, got (%d, %d)", td, tb)
	}
	if cd, cb := readScope("channel:vertex-reap"); cd != 0 || cb != 0 {
		t.Fatalf("expected channel inflight restored to (0,0) by reaper, got (%d, %d)", cd, cb)
	}

	var count int
	if err := l.db.QueryRow(`SELECT COUNT(*) FROM active_background_deposits WHERE interaction_id = 'v1_dr_reap_1'`).Scan(&count); err != nil {
		t.Fatalf("count active_background_deposits: %v", err)
	}
	if count != 0 {
		t.Fatalf("expected expired SQL row deleted by reaper, got %d", count)
	}

	if err := l.Close(); err != nil {
		t.Fatalf("close ledger: %v", err)
	}
	l.reaperMu.Lock()
	done := l.reaperDone
	l.reaperMu.Unlock()
	if done != nil {
		t.Fatalf("expected reaper to be stopped cleanly on Close")
	}
}

func TestBackgroundDepositLazyEvictionOnReserve(t *testing.T) {
	l, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open ledger: %v", err)
	}
	defer l.Close()

	// Disable periodic reaper so only Reserve's on-demand expiry sweep can evict holds.
	l.stopReaper()

	// 1. Concurrency cap lazy eviction.
	concBudget := config.BudgetConfig{DailyUSD: 20.00, MaxBGConcurrency: 1}
	ls1, err := l.Reserve("tok-lazy-conc", "ch-lazy-conc", catalog.USDToMicro(2.00), true, concBudget, concBudget)
	if err != nil {
		t.Fatalf("reserve 1: %v", err)
	}
	if err := ls1.KeepForBackgroundJob("v1_lazy_conc", 25*time.Millisecond); err != nil {
		t.Fatalf("keep 1: %v", err)
	}
	if _, err := l.Reserve("tok-lazy-conc", "ch-lazy-conc", catalog.USDToMicro(2.00), true, concBudget, concBudget); !errors.Is(err, ErrConcurrencyExceeded) {
		t.Fatalf("expected ErrConcurrencyExceeded before expiry, got %v", err)
	}
	time.Sleep(40 * time.Millisecond)

	ls2, err := l.Reserve("tok-lazy-conc", "ch-lazy-conc", catalog.USDToMicro(2.00), true, concBudget, concBudget)
	if err != nil {
		t.Fatalf("expected Reserve to admit after lazy concurrency eviction, got %v", err)
	}
	ls2.Release()

	// 2. Budget cap lazy eviction.
	capBudget := config.BudgetConfig{DailyUSD: 2.00, MaxBGConcurrency: 5}
	ls3, err := l.Reserve("tok-lazy-cap", "ch-lazy-cap", catalog.USDToMicro(2.00), true, capBudget, capBudget)
	if err != nil {
		t.Fatalf("reserve 3: %v", err)
	}
	if err := ls3.KeepForBackgroundJob("v1_lazy_cap", 25*time.Millisecond); err != nil {
		t.Fatalf("keep 3: %v", err)
	}
	if _, err := l.Reserve("tok-lazy-cap", "ch-lazy-cap", catalog.USDToMicro(2.00), true, capBudget, capBudget); !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("expected ErrBudgetExceeded before expiry, got %v", err)
	}
	time.Sleep(40 * time.Millisecond)

	ls4, err := l.Reserve("tok-lazy-cap", "ch-lazy-cap", catalog.USDToMicro(2.00), true, capBudget, capBudget)
	if err != nil {
		t.Fatalf("expected Reserve to admit after lazy budget eviction, got %v", err)
	}
	ls4.Release()

	for _, st := range l.SnapshotStats() {
		if st.InflightDepositUSD != 0 || st.InflightBGConcurrency != 0 {
			t.Fatalf("expected zero inflight holds after lazy eviction + release, got %+v", st)
		}
	}
}

func TestSnapshotStatsPrunesExpiredBackgroundHolds(t *testing.T) {
	l, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open ledger: %v", err)
	}
	defer l.Close()

	l.stopReaper()

	budget := config.BudgetConfig{DailyUSD: 10.00, MaxBGConcurrency: 2}
	ls, err := l.Reserve("tok-snap", "ch-snap", catalog.USDToMicro(5.00), true, budget, budget)
	if err != nil {
		t.Fatalf("reserve: %v", err)
	}
	if err := ls.KeepForBackgroundJob("v1_snap_exp", 25*time.Millisecond); err != nil {
		t.Fatalf("keep: %v", err)
	}

	// Before expiry: hold must be visible.
	foundBefore := false
	for _, st := range l.SnapshotStats() {
		if st.ScopeType == "token" && st.ScopeID == "tok-snap" && st.InflightDepositUSD >= 4.99 && st.InflightBGConcurrency == 1 {
			foundBefore = true
		}
	}
	if !foundBefore {
		t.Fatalf("expected active bg hold before expiry in SnapshotStats")
	}

	time.Sleep(40 * time.Millisecond)

	// After expiry: SnapshotStats must prune and report zero inflight holds.
	for _, st := range l.SnapshotStats() {
		if st.InflightDepositUSD != 0 || st.InflightBGConcurrency != 0 {
			t.Fatalf("expected zero inflight bg holds after expiry in SnapshotStats, got %+v", st)
		}
	}
}

func TestCompleteBackgroundJobCrossReplicaSQLFallbackAndWebhooks(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "cluster.db")

	var alertsMu sync.Mutex
	alerts := make(map[string]int)
	alertCh := make(chan string, 10)
	whSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			ScopeType string `json:"scope_type"`
			ScopeID   string `json:"scope_id"`
			Threshold int    `json:"threshold"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err == nil {
			key := payload.ScopeType + ":" + payload.ScopeID
			alertsMu.Lock()
			alerts[key]++
			alertsMu.Unlock()
			alertCh <- key
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer whSrv.Close()

	liveCfg := &config.Config{
		Tokens: []config.ClientToken{
			{
				ID: "tok-multi",
				Budget: config.BudgetConfig{
					DailyUSD: 2.00,
					Webhooks: []config.WebhookTarget{{URL: whSrv.URL, Thresholds: []int{50}}},
				},
			},
		},
		Upstreams: config.UpstreamsConfig{
			Vertex: []config.VertexChannel{
				{
					ID: "ch-multi",
					Budget: config.BudgetConfig{
						DailyUSD: 2.00,
						Webhooks: []config.WebhookTarget{{URL: whSrv.URL, Thresholds: []int{50}}},
					},
				},
			},
		},
	}

	replicaA, err := Open(dbPath)
	if err != nil {
		t.Fatalf("open replicaA: %v", err)
	}
	defer replicaA.Close()

	replicaB, err := Open(dbPath)
	if err != nil {
		t.Fatalf("open replicaB: %v", err)
	}
	defer replicaB.Close()
	replicaB.SetBudgetResolver(BudgetResolverFromConfig(func() *config.Config { return liveCfg }))

	// Replica A creates and persists a background hold.
	ls, err := replicaA.Reserve("tok-multi", "ch-multi", catalog.USDToMicro(2.00), true, config.BudgetConfig{}, config.BudgetConfig{})
	if err != nil {
		t.Fatalf("replicaA reserve: %v", err)
	}
	if err := ls.KeepForBackgroundJob("v1_cross_1", time.Hour); err != nil {
		t.Fatalf("replicaA keep: %v", err)
	}

	if _, ok := replicaB.bgLeases.Load("v1_cross_1"); ok {
		t.Fatalf("replicaB should not have v1_cross_1 in local bgLeases")
	}

	// Replica B settles via SQL fallback and fires live budget webhooks.
	if !replicaB.CompleteBackgroundJob("v1_cross_1", UsageLogEntry{
		RequestID:     "req-cross-1",
		BackendFamily: "vertex",
		Model:         "deep-research-preview-04-2026",
		CostMicroUSD:  catalog.USDToMicro(1.20),
		StatusCode:    200,
	}) {
		t.Fatalf("expected replicaB CompleteBackgroundJob to return true via SQL fallback")
	}

	// Duplicate completion on either replica must return false (exactly-once settlement).
	if replicaB.CompleteBackgroundJob("v1_cross_1", UsageLogEntry{RequestID: "req-dup-b", CostMicroUSD: catalog.USDToMicro(1.20)}) {
		t.Fatalf("expected second CompleteBackgroundJob on replicaB to return false")
	}
	if replicaA.CompleteBackgroundJob("v1_cross_1", UsageLogEntry{RequestID: "req-dup-a", CostMicroUSD: catalog.USDToMicro(1.20)}) {
		t.Fatalf("expected duplicate CompleteBackgroundJob on replicaA to return false")
	}

	// Verify exactly 1 usage_logs row was written.
	var logCount int
	if err := replicaB.db.QueryRow(`SELECT COUNT(*) FROM usage_logs WHERE request_id IN ('req-cross-1','req-dup-b','req-dup-a')`).Scan(&logCount); err != nil {
		t.Fatalf("count usage_logs: %v", err)
	}
	if logCount != 1 {
		t.Fatalf("expected exactly 1 settled usage_logs row, got %d", logCount)
	}

	// Wait for both token and channel webhooks to fire using live config budgets.
	gotScopes := map[string]bool{}
	timeout := time.After(3 * time.Second)
	for len(gotScopes) < 2 {
		select {
		case k := <-alertCh:
			gotScopes[k] = true
		case <-timeout:
			t.Fatalf("timed out waiting for live budget webhooks, got %v", gotScopes)
		}
	}
	if !gotScopes["token:tok-multi"] || !gotScopes["channel:ch-multi"] {
		t.Fatalf("expected webhooks for token:tok-multi and channel:ch-multi, got %v", gotScopes)
	}

	// Also verify restart preloadCounters + live budget resolver fires webhooks.
	lsRestart, err := replicaA.Reserve("tok-restart", "ch-restart", catalog.USDToMicro(2.00), true, config.BudgetConfig{}, config.BudgetConfig{})
	if err != nil {
		t.Fatalf("replicaA reserve restart: %v", err)
	}
	if err := lsRestart.KeepForBackgroundJob("v1_restart_1", time.Hour); err != nil {
		t.Fatalf("replicaA keep restart: %v", err)
	}
	_ = replicaA.Close()

	replicaC, err := Open(dbPath)
	if err != nil {
		t.Fatalf("open replicaC after restart: %v", err)
	}
	defer replicaC.Close()
	restartCfg := &config.Config{
		Tokens: []config.ClientToken{
			{
				ID: "tok-restart",
				Budget: config.BudgetConfig{
					DailyUSD: 2.00,
					Webhooks: []config.WebhookTarget{{URL: whSrv.URL, Thresholds: []int{50}}},
				},
			},
		},
	}
	replicaC.SetBudgetResolver(BudgetResolverFromConfig(func() *config.Config { return restartCfg }))
	if !replicaC.CompleteBackgroundJob("v1_restart_1", UsageLogEntry{
		RequestID:    "req-restart-1",
		CostMicroUSD: catalog.USDToMicro(1.50),
		StatusCode:   200,
	}) {
		t.Fatalf("expected replicaC CompleteBackgroundJob after restart to return true")
	}

	select {
	case k := <-alertCh:
		if k != "token:tok-restart" {
			t.Fatalf("expected token:tok-restart webhook after restart, got %q", k)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for post-restart budget webhook")
	}
}

func TestReaperAndCompleteBackgroundJobConcurrentRace(t *testing.T) {
	l, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open ledger: %v", err)
	}
	defer l.Close()

	l.stopReaper()

	dep := catalog.USDToMicro(2.00)
	budget := config.BudgetConfig{DailyUSD: 1000.00, MaxBGConcurrency: 100}

	// Keep one non-expiring sentinel background job active throughout to detect any double-release or underflow.
	sentinel, err := l.Reserve("tok-race", "ch-race", dep, true, budget, budget)
	if err != nil {
		t.Fatalf("reserve sentinel: %v", err)
	}
	if err := sentinel.KeepForBackgroundJob("v1_sentinel", time.Hour); err != nil {
		t.Fatalf("keep sentinel: %v", err)
	}

	for i := 0; i < 40; i++ {
		id := "v1_race_" + time.Now().Format("150405.000000000")
		ls, err := l.Reserve("tok-race", "ch-race", dep, true, budget, budget)
		if err != nil {
			t.Fatalf("iter %d reserve: %v", i, err)
		}
		if err := ls.KeepForBackgroundJob(id, 5*time.Millisecond); err != nil {
			t.Fatalf("iter %d keep: %v", i, err)
		}
		time.Sleep(8 * time.Millisecond)

		var completed atomic.Int32
		start := make(chan struct{})
		var wg sync.WaitGroup
		for g := 0; g < 2; g++ {
			wg.Add(2)
			go func() {
				defer wg.Done()
				<-start
				l.reapExpiredBackgroundDeposits(l.now())
			}()
			go func() {
				defer wg.Done()
				<-start
				if l.CompleteBackgroundJob(id, UsageLogEntry{
					RequestID:    id,
					CostMicroUSD: catalog.USDToMicro(0.10),
					StatusCode:   200,
				}) {
					completed.Add(1)
				}
			}()
		}
		close(start)
		wg.Wait()

		if completed.Load() > 1 {
			t.Fatalf("iter %d: expected at most 1 CompleteBackgroundJob winner, got %d", i, completed.Load())
		}

		// Sentinel's exact $2.00 deposit and 1 BG slot must remain intact (no double-release or underflow).
		for _, st := range l.SnapshotStats() {
			if st.ScopeID == "tok-race" || st.ScopeID == "ch-race" {
				if st.InflightBGConcurrency != 1 || st.InflightDepositUSD < 1.99 || st.InflightDepositUSD > 2.01 {
					t.Fatalf("iter %d: counter corruption on %s:%s -> %+v", i, st.ScopeType, st.ScopeID, st)
				}
			}
		}
	}

	if !l.CompleteBackgroundJob("v1_sentinel", UsageLogEntry{RequestID: "sentinel", CostMicroUSD: 0, StatusCode: 200}) {
		t.Fatalf("expected sentinel completion to succeed")
	}
	for _, st := range l.SnapshotStats() {
		if st.InflightDepositUSD != 0 || st.InflightBGConcurrency != 0 {
			t.Fatalf("expected zero inflight holds after sentinel completion, got %+v", st)
		}
	}
}

func TestQueryUsageFiltersAndCursorPagination(t *testing.T) {
	l, err := Open(filepath.Join(t.TempDir(), "usage-filter.db"))
	if err != nil {
		t.Fatalf("open ledger: %v", err)
	}
	defer l.Close()

	entries := []UsageLogEntry{
		{
			RequestID:        "req_alpha_001",
			TokenID:          "tok-dev",
			ChannelID:        "vertex-us",
			BackendFamily:    "vertex",
			Model:            "gemini-2.5-pro",
			ServiceTier:      "standard",
			PromptTokens:     1000,
			CachedTokens:     200,
			CacheWriteTokens: 50,
			OutputTokens:     300,
			ThinkingTokens:   450,
			GroundingQueries: 2,
			LiveAudioSeconds: 1.5,
			LiveVideoSeconds: 0.5,
			CostMicroUSD:     12345,
			StatusCode:       200,
			LatencyMS:        410,
		},
		{
			RequestID:     "req_beta_002",
			TokenID:       "tok-ci",
			ChannelID:     "ais-free",
			BackendFamily: "aistudio",
			Model:         "gemini-2.5-flash",
			ServiceTier:   "flex",
			PromptTokens:  500,
			OutputTokens:  100,
			CostMicroUSD:  800,
			StatusCode:    429,
			LatencyMS:     90,
		},
		{
			RequestID:     "req_alpha_003",
			TokenID:       "tok-dev",
			ChannelID:     "vertex-us",
			BackendFamily: "vertex",
			Model:         "gemini-2.5-pro",
			ServiceTier:   "priority",
			PromptTokens:  2000,
			OutputTokens:  600,
			CostMicroUSD:  25000,
			StatusCode:    200,
			LatencyMS:     820,
		},
		{
			RequestID:     "req_gamma_004",
			TokenID:       "tok-dev",
			ChannelID:     "ais-free",
			BackendFamily: "aistudio",
			Model:         "gemini-2.5-flash",
			ServiceTier:   "standard",
			PromptTokens:  300,
			OutputTokens:  80,
			CostMicroUSD:  400,
			StatusCode:    200,
			LatencyMS:     150,
		},
	}

	for _, e := range entries {
		ls, err := l.Reserve(e.TokenID, e.ChannelID, 0, false, config.BudgetConfig{}, config.BudgetConfig{})
		if err != nil {
			t.Fatalf("reserve: %v", err)
		}
		ls.Settle(e)
	}

	// 1. Combined filter: token_id + channel_id + model + status_code + request_id substring.
	logs, nextID, err := l.QueryUsage(UsageQuery{
		TokenID:    "tok-dev",
		ChannelID:  "vertex-us",
		Model:      "gemini-2.5-pro",
		StatusCode: 200,
		RequestID:  "alpha",
		Limit:      10,
	})
	if err != nil {
		t.Fatalf("QueryUsage combined: %v", err)
	}
	if len(logs) != 2 || nextID != 0 {
		t.Fatalf("expected 2 matching logs with nextID=0, got len=%d nextID=%d", len(logs), nextID)
	}
	if logs[0].RequestID != "req_alpha_003" || logs[1].RequestID != "req_alpha_001" {
		t.Fatalf("unexpected order: %q, %q", logs[0].RequestID, logs[1].RequestID)
	}
	// Verify all rich telemetry fields round-trip accurately.
	if logs[1].CacheWriteTokens != 50 || logs[1].ThinkingTokens != 450 || logs[1].GroundingQueries != 2 || logs[1].LiveAudioSeconds != 1.5 || logs[1].LiveVideoSeconds != 0.5 {
		t.Fatalf("rich usage telemetry lost: %+v", logs[1])
	}

	// 2. Cursor pagination across 2 pages of size 2.
	page1, cursor1, err := l.QueryUsage(UsageQuery{Limit: 2})
	if err != nil {
		t.Fatalf("QueryUsage page1: %v", err)
	}
	if len(page1) != 2 || cursor1 != page1[1].ID || cursor1 <= 0 {
		t.Fatalf("expected 2 rows and next cursor %d, got len=%d cursor=%d", page1[1].ID, len(page1), cursor1)
	}
	page2, cursor2, err := l.QueryUsage(UsageQuery{BeforeID: cursor1, Limit: 2})
	if err != nil {
		t.Fatalf("QueryUsage page2: %v", err)
	}
	if len(page2) != 2 || cursor2 != 0 {
		t.Fatalf("expected 2 rows on final page with cursor=0, got len=%d cursor=%d", len(page2), cursor2)
	}
	if page2[0].ID >= page1[1].ID {
		t.Fatalf("expected strictly decreasing IDs across pages: page1[1]=%d page2[0]=%d", page1[1].ID, page2[0].ID)
	}

	// 3. Status code filter alone.
	errLogs, _, err := l.QueryUsage(UsageQuery{StatusCode: 429})
	if err != nil || len(errLogs) != 1 || errLogs[0].RequestID != "req_beta_002" {
		t.Fatalf("expected single 429 log, got len=%d err=%v", len(errLogs), err)
	}
}
