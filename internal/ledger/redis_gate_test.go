package ledger

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"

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
