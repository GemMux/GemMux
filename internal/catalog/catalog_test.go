package catalog

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSyncRemotePricingSanityGuards(t *testing.T) {
	cat := New()

	// 1. Valid remote payload updates pricing and sync metadata.
	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[{"model_id":"gemini-4-custom","input_per_1m":2.5,"output_per_1m":12.0,"cache_read_mult":0.05,"deposit_usd":0.08}]`))
	}))
	defer okSrv.Close()

	n, err := cat.SyncRemotePricing(context.Background(), okSrv.Client(), okSrv.URL)
	if err != nil || n != 1 {
		t.Fatalf("expected 1 synced spec, got n=%d err=%v", n, err)
	}
	if got := cat.PricingFor("gemini-4-custom", nil); got.InputPer1M != 2.5 || got.OutputPer1M != 12.0 {
		t.Fatalf("unexpected synced pricing: %+v", got)
	}
	if st := cat.PricingSyncStatus(); st.LastSyncCount != 1 || st.LastSyncedAt == "" || st.LastSyncError != "" {
		t.Fatalf("unexpected sync status: %+v", st)
	}

	// 2. Malformed/anomalous negative rate is rejected without corrupting existing catalog.
	badSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[{"model_id":"gemini-4-neon","input_per_1m":-5.0,"output_per_1m":15.0}]`))
	}))
	defer badSrv.Close()

	if _, err := cat.SyncRemotePricing(context.Background(), badSrv.Client(), badSrv.URL); err == nil {
		t.Fatalf("expected negative rate to be rejected")
	}
	if got := cat.PricingFor("gemini-4-neon", nil); got.InputPer1M != 3.00 {
		t.Fatalf("existing built-in pricing must not be corrupted: %+v", got)
	}
}
