package ledger

import (
	"context"
	"errors"
	"math"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"

	"github.com/gemmux/gemmux/internal/catalog"
	"github.com/gemmux/gemmux/internal/config"
)

func TestRedisGateDistributedConcurrencyAndBudget(t *testing.T) {
	mr := miniredis.RunT(t)
	redisURL := "redis://" + mr.Addr() + "/0"

	// Simulate two independent GemMux replicas backed by the same Redis gate.
	l1, err := OpenWithStorage(context.Background(), ":memory:", config.StorageConfig{
		Driver:           "sqlite",
		RedisURL:         redisURL,
		RedisKeyPrefix:   "test:",
		RedisLeaseTTLSec: 60,
	})
	if err != nil {
		t.Fatalf("open replica 1: %v", err)
	}
	defer l1.Close()

	l2, err := OpenWithStorage(context.Background(), ":memory:", config.StorageConfig{
		Driver:           "sqlite",
		RedisURL:         redisURL,
		RedisKeyPrefix:   "test:",
		RedisLeaseTTLSec: 60,
	})
	if err != nil {
		t.Fatalf("open replica 2: %v", err)
	}
	defer l2.Close()

	budget := config.BudgetConfig{
		DailyUSD:       1.00,
		MaxConcurrency: 3,
	}
	dep := catalog.USDToMicro(0.40)

	// Concurrently fire 10 reservations across both replicas; budget $1.00 with $0.40 deposit allows at most 2.
	var okCount atomic.Int32
	var leasesMu sync.Mutex
	var leases []*Lease
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			led := l1
			if idx%2 == 1 {
				led = l2
			}
			ls, rErr := led.Reserve("tok-cluster", "ch-vertex", dep, false, budget, budget)
			if rErr == nil {
				okCount.Add(1)
				leasesMu.Lock()
				leases = append(leases, ls)
				leasesMu.Unlock()
			} else if !errors.Is(rErr, ErrBudgetExceeded) && !errors.Is(rErr, ErrConcurrencyExceeded) {
				t.Errorf("unexpected error: %v", rErr)
			}
		}(i)
	}
	wg.Wait()

	if got := okCount.Load(); got != 2 {
		t.Fatalf("expected exactly 2 cluster-wide reservations ($0.80 <= $1.00), got %d", got)
	}

	// Settle both leases for $0.30 each ($0.60 total spent) -> leaves $0.40 remaining.
	for _, ls := range leases {
		ls.Settle(UsageLogEntry{
			RequestID:     "req-cluster",
			TokenID:       "tok-cluster",
			ChannelID:     "ch-vertex",
			BackendFamily: "vertex",
			Model:         "gemini-4-neon",
			CostMicroUSD:  catalog.USDToMicro(0.30),
			StatusCode:    200,
		})
	}

	// Replica 2 should now admit exactly 1 more $0.40 deposit ($0.60 + $0.40 == $1.00) and reject the next.
	ls3, err := l2.Reserve("tok-cluster", "ch-vertex", dep, false, budget, budget)
	if err != nil {
		t.Fatalf("expected 3rd reservation to pass after settlement, got: %v", err)
	}
	defer ls3.Release()

	if _, err := l1.Reserve("tok-cluster", "ch-vertex", dep, false, budget, budget); !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("expected ErrBudgetExceeded across replicas, got: %v", err)
	}
}

func TestRedisGateSettlePreservesTTLAndDeletesZeroedKeys(t *testing.T) {
	mr := miniredis.RunT(t)
	redisURL := "redis://" + mr.Addr() + "/0"

	led, err := OpenWithStorage(context.Background(), ":memory:", config.StorageConfig{
		Driver:           "sqlite",
		RedisURL:         redisURL,
		RedisKeyPrefix:   "ttltest:",
		RedisLeaseTTLSec: 60,
	})
	if err != nil {
		t.Fatalf("open ledger: %v", err)
	}
	defer led.Close()

	budget := config.BudgetConfig{
		DailyUSD:       10.00,
		MaxConcurrency: 5,
	}
	dep := catalog.USDToMicro(0.40)

	ls1, err := led.Reserve("tok-ttl", "ch-ttl", dep, false, budget, budget)
	if err != nil {
		t.Fatalf("reserve 1: %v", err)
	}
	ls2, err := led.Reserve("tok-ttl", "ch-ttl", dep, false, budget, budget)
	if err != nil {
		t.Fatalf("reserve 2: %v", err)
	}

	tokDepKey := "ttltest:inflight:deposit:token:tok-ttl"
	tokConcKey := "ttltest:inflight:conc:token:tok-ttl"
	chDepKey := "ttltest:inflight:deposit:channel:ch-ttl"
	chConcKey := "ttltest:inflight:conc:channel:ch-ttl"

	// Advance clock so remaining TTL is ~40s, allowing us to verify KEEPTTL preserves it
	// rather than stripping it or resetting it to 60s.
	mr.FastForward(20 * time.Second)

	ls1.Settle(UsageLogEntry{
		RequestID:     "req-ttl-1",
		TokenID:       "tok-ttl",
		ChannelID:     "ch-ttl",
		BackendFamily: "vertex",
		Model:         "gemini-2.5-pro",
		CostMicroUSD:  catalog.USDToMicro(0.10),
		StatusCode:    200,
	})

	for _, k := range []string{tokDepKey, tokConcKey, chDepKey, chConcKey} {
		if !mr.Exists(k) {
			t.Fatalf("expected key %s to exist while 1 lease remains inflight", k)
		}
		ttl := mr.TTL(k)
		if ttl <= 0 || ttl > 45*time.Second {
			t.Fatalf("expected preserved TTL in (0, 45s] for %s, got %v", k, ttl)
		}
	}

	// Settle the remaining lease; counters hit 0 and keys must be deleted.
	ls2.Settle(UsageLogEntry{
		RequestID:     "req-ttl-2",
		TokenID:       "tok-ttl",
		ChannelID:     "ch-ttl",
		BackendFamily: "vertex",
		Model:         "gemini-2.5-pro",
		CostMicroUSD:  catalog.USDToMicro(0.10),
		StatusCode:    200,
	})

	for _, k := range []string{tokDepKey, tokConcKey, chDepKey, chConcKey} {
		if mr.Exists(k) {
			t.Fatalf("expected zeroed inflight key %s to be deleted, still exists with TTL=%v", k, mr.TTL(k))
		}
	}
}

func TestRedisGateSettleRestoresTTLOnLegacyKeysWithoutTTL(t *testing.T) {
	mr := miniredis.RunT(t)
	redisURL := "redis://" + mr.Addr() + "/0"

	led, err := OpenWithStorage(context.Background(), ":memory:", config.StorageConfig{
		Driver:           "sqlite",
		RedisURL:         redisURL,
		RedisKeyPrefix:   "healtest:",
		RedisLeaseTTLSec: 60,
	})
	if err != nil {
		t.Fatalf("open ledger: %v", err)
	}
	defer led.Close()

	budget := config.BudgetConfig{
		DailyUSD:       10.00,
		MaxConcurrency: 5,
	}
	dep := catalog.USDToMicro(0.50)

	ls1, err := led.Reserve("tok-heal", "ch-heal", dep, false, budget, budget)
	if err != nil {
		t.Fatalf("reserve 1: %v", err)
	}
	ls2, err := led.Reserve("tok-heal", "ch-heal", dep, false, budget, budget)
	if err != nil {
		t.Fatalf("reserve 2: %v", err)
	}
	defer ls2.Release()

	// Simulate pre-fix bare SET leaving inflight keys with no TTL (TTL == -1 in Redis / 0 in miniredis).
	tokDepKey := "healtest:inflight:deposit:token:tok-heal"
	tokConcKey := "healtest:inflight:conc:token:tok-heal"
	if err := mr.Set(tokDepKey, "1000000"); err != nil {
		t.Fatalf("set %s: %v", tokDepKey, err)
	}
	if err := mr.Set(tokConcKey, "2"); err != nil {
		t.Fatalf("set %s: %v", tokConcKey, err)
	}
	if ttl := mr.TTL(tokDepKey); ttl != 0 {
		t.Fatalf("expected no TTL before settlement, got %v", ttl)
	}

	// Settling one lease leaves nxt > 0; settleLua must re-apply EX leaseTTL.
	ls1.Release()

	for _, k := range []string{tokDepKey, tokConcKey} {
		ttl := mr.TTL(k)
		if ttl < 55*time.Second || ttl > 60*time.Second {
			t.Fatalf("expected self-healed TTL near 60s for %s, got %v", k, ttl)
		}
	}
}

func TestRedisGateSnapshotStatsCrossReplicaAndFallback(t *testing.T) {
	mr := miniredis.RunT(t)
	redisURL := "redis://" + mr.Addr() + "/0"

	l1, err := OpenWithStorage(context.Background(), ":memory:", config.StorageConfig{
		Driver:           "sqlite",
		RedisURL:         redisURL,
		RedisKeyPrefix:   "snap:",
		RedisLeaseTTLSec: 120,
	})
	if err != nil {
		t.Fatalf("open replica 1: %v", err)
	}
	defer l1.Close()

	l2, err := OpenWithStorage(context.Background(), ":memory:", config.StorageConfig{
		Driver:           "sqlite",
		RedisURL:         redisURL,
		RedisKeyPrefix:   "snap:",
		RedisLeaseTTLSec: 120,
	})
	if err != nil {
		t.Fatalf("open replica 2: %v", err)
	}
	defer l2.Close()

	budget := config.BudgetConfig{
		DailyUSD:         10.00,
		MaxConcurrency:   5,
		MaxBGConcurrency: 5,
	}

	// Replica 1 holds 1 interactive lease ($0.40) and 1 background lease ($0.25),
	// and settles 1 completed lease ($0.15) on a channel ID containing a colon.
	lsInteractive, err := l1.Reserve("tok-alpha", "ch:us-central1:prod", catalog.USDToMicro(0.40), false, budget, budget)
	if err != nil {
		t.Fatalf("reserve interactive: %v", err)
	}
	defer lsInteractive.Release()

	lsBG, err := l1.Reserve("tok-alpha", "ch:us-central1:prod", catalog.USDToMicro(0.25), true, budget, budget)
	if err != nil {
		t.Fatalf("reserve bg: %v", err)
	}
	defer lsBG.Release()

	lsSettled, err := l1.Reserve("tok-alpha", "ch:us-central1:prod", catalog.USDToMicro(0.20), false, budget, budget)
	if err != nil {
		t.Fatalf("reserve settled: %v", err)
	}
	lsSettled.Settle(UsageLogEntry{
		RequestID:     "req-snap-1",
		TokenID:       "tok-alpha",
		ChannelID:     "ch:us-central1:prod",
		BackendFamily: "vertex",
		Model:         "gemini-2.5-pro",
		CostMicroUSD:  catalog.USDToMicro(0.15),
		StatusCode:    200,
	})

	// Replica 2 has no local scopes, but SnapshotStats must surface Replica 1's live Redis holds and spend.
	stats := l2.SnapshotStats()
	byKey := make(map[string]ScopeStats, len(stats))
	for _, st := range stats {
		byKey[st.ScopeType+":"+st.ScopeID] = st
	}

	for _, wantKey := range []string{"token:tok-alpha", "channel:ch:us-central1:prod"} {
		st, ok := byKey[wantKey]
		if !ok {
			t.Fatalf("expected replica 2 SnapshotStats to include %s, got %+v", wantKey, stats)
		}
		if math.Abs(st.DailySpentUSD-0.15) > 1e-6 || math.Abs(st.MonthlySpentUSD-0.15) > 1e-6 || math.Abs(st.TotalSpentUSD-0.15) > 1e-6 {
			t.Fatalf("unexpected settled spend for %s: %+v", wantKey, st)
		}
		if math.Abs(st.InflightDepositUSD-0.65) > 1e-6 {
			t.Fatalf("expected inflight deposit $0.65 for %s, got %+v", wantKey, st)
		}
		if st.InflightConcurrency != 1 || st.InflightBGConcurrency != 1 {
			t.Fatalf("expected inflight conc=1 and bg_conc=1 for %s, got %+v", wantKey, st)
		}
	}

	// Simulate Redis outage: Replica 1 must gracefully fall back to local l.scopes.
	mr.Close()

	fallbackStats := l1.SnapshotStats()
	fbByKey := make(map[string]ScopeStats, len(fallbackStats))
	for _, st := range fallbackStats {
		fbByKey[st.ScopeType+":"+st.ScopeID] = st
	}
	st, ok := fbByKey["token:tok-alpha"]
	if !ok {
		t.Fatalf("expected fallback SnapshotStats to include local scope token:tok-alpha, got %+v", fallbackStats)
	}
	if math.Abs(st.InflightDepositUSD-0.65) > 1e-6 || st.InflightConcurrency != 1 || st.InflightBGConcurrency != 1 {
		t.Fatalf("unexpected fallback counters for token:tok-alpha: %+v", st)
	}
}

func TestRedisGateReaperAndCrossReplicaBackgroundSettlement(t *testing.T) {
	mr := miniredis.RunT(t)
	redisURL := "redis://" + mr.Addr() + "/0"
	dbPath := t.TempDir() + "/shared.db"

	l1, err := OpenWithStorage(context.Background(), dbPath, config.StorageConfig{
		Driver:           "sqlite",
		RedisURL:         redisURL,
		RedisKeyPrefix:   "bgtest:",
		RedisLeaseTTLSec: 120,
	})
	if err != nil {
		t.Fatalf("open replica 1: %v", err)
	}
	defer l1.Close()

	l2, err := OpenWithStorage(context.Background(), dbPath, config.StorageConfig{
		Driver:           "sqlite",
		RedisURL:         redisURL,
		RedisKeyPrefix:   "bgtest:",
		RedisLeaseTTLSec: 120,
	})
	if err != nil {
		t.Fatalf("open replica 2: %v", err)
	}
	defer l2.Close()

	budget := config.BudgetConfig{
		DailyUSD:         10.00,
		MaxBGConcurrency: 1,
	}
	dep := catalog.USDToMicro(2.00)

	// 1. Expired background hold on replica 1 must be evicted by the runtime reaper,
	//    releasing matching RedisGate inflight deposit and bg_conc keys.
	l1.startReaper(10 * time.Millisecond)
	lsExp, err := l1.Reserve("tok-reap", "ch-reap", dep, true, budget, budget)
	if err != nil {
		t.Fatalf("reserve bg for reaper: %v", err)
	}
	if err := lsExp.KeepForBackgroundJob("bg-redis-exp-1", 30*time.Millisecond); err != nil {
		t.Fatalf("keep bg for reaper: %v", err)
	}

	tokDepKey := "bgtest:inflight:deposit:token:tok-reap"
	tokBGKey := "bgtest:inflight:bg_conc:token:tok-reap"
	chDepKey := "bgtest:inflight:deposit:channel:ch-reap"
	chBGKey := "bgtest:inflight:bg_conc:channel:ch-reap"

	for _, k := range []string{tokDepKey, tokBGKey, chDepKey, chBGKey} {
		if !mr.Exists(k) {
			t.Fatalf("expected redis key %s to exist while bg job is active", k)
		}
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if !mr.Exists(tokDepKey) && !mr.Exists(tokBGKey) && !mr.Exists(chDepKey) && !mr.Exists(chBGKey) {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	for _, k := range []string{tokDepKey, tokBGKey, chDepKey, chBGKey} {
		if mr.Exists(k) {
			t.Fatalf("expected reaper to clear expired redis key %s", k)
		}
	}

	// 2. Cross-replica fallback completion on replica 2 must release RedisGate counters
	//    and record actual spend once even though replica 2 has no local bgLeases entry.
	lsCross, err := l1.Reserve("tok-cross", "ch-cross", dep, true, budget, budget)
	if err != nil {
		t.Fatalf("reserve bg for cross-replica: %v", err)
	}
	if err := lsCross.KeepForBackgroundJob("bg-redis-cross-1", time.Hour); err != nil {
		t.Fatalf("keep bg for cross-replica: %v", err)
	}

	if _, ok := l2.bgLeases.Load("bg-redis-cross-1"); ok {
		t.Fatalf("replica 2 should not have bg-redis-cross-1 in local bgLeases")
	}

	ok := l2.CompleteBackgroundJob("bg-redis-cross-1", UsageLogEntry{
		RequestID:     "req-cross-redis",
		BackendFamily: "vertex",
		Model:         "deep-research-preview-04-2026",
		CostMicroUSD:  catalog.USDToMicro(1.10),
		StatusCode:    200,
	})
	if !ok {
		t.Fatalf("expected replica 2 CompleteBackgroundJob to succeed via SQL fallback")
	}
	if l1.CompleteBackgroundJob("bg-redis-cross-1", UsageLogEntry{CostMicroUSD: catalog.USDToMicro(1.10)}) {
		t.Fatalf("expected duplicate CompleteBackgroundJob on replica 1 to return false")
	}

	for _, k := range []string{
		"bgtest:inflight:deposit:token:tok-cross",
		"bgtest:inflight:bg_conc:token:tok-cross",
		"bgtest:inflight:deposit:channel:ch-cross",
		"bgtest:inflight:bg_conc:channel:ch-cross",
	} {
		if mr.Exists(k) {
			t.Fatalf("expected cross-replica completion to clear redis key %s", k)
		}
	}

	stats := l2.SnapshotStats()
	foundTok := false
	for _, st := range stats {
		if st.ScopeType == "token" && st.ScopeID == "tok-cross" {
			foundTok = true
			if st.InflightDepositUSD != 0 || st.InflightBGConcurrency != 0 {
				t.Fatalf("expected zero inflight bg holds after cross-replica completion, got %+v", st)
			}
			if math.Abs(st.DailySpentUSD-1.10) > 1e-6 {
				t.Fatalf("expected daily spend $1.10, got %+v", st)
			}
		}
	}
	if !foundTok {
		t.Fatalf("expected token:tok-cross in SnapshotStats, got %+v", stats)
	}
}
