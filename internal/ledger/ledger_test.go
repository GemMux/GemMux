package ledger

import (
	"errors"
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
