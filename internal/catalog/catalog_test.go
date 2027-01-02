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

func Test202612PricingCatalogAndVideoOutputSplit(t *testing.T) {
	cat := New()

	// gemini-omni-1.2-flash: 1M total output = 500k text ($9/1M = $4.50) + 500k video ($12/1M = $6.00) = $10.50 (no double count!)
	omniCost := cat.CalculateCostMicroUSD(nil, UsageMetrics{
		Model:             "gemini-omni-1.2-flash",
		OutputTokens:      1_000_000,
		VideoOutputTokens: 500_000,
	})
	if omniCost != 10_500_000 {
		t.Fatalf("expected gemini-omni-1.2-flash split cost 10_500_000 microUSD ($10.50), got %d", omniCost)
	}

	// genie-4: 10 seconds interactive rendering at $0.10/sec ($6/min) = $1.00
	genieCost := cat.CalculateCostMicroUSD(nil, UsageMetrics{
		Model:            "genie-4",
		LiveVideoSeconds: 10,
	})
	if genieCost != 1_000_000 {
		t.Fatalf("expected genie-4 10s cost 1_000_000 microUSD ($1.00), got %d", genieCost)
	}

	// gemini-decision-2: 1M input tokens at priority tier ($0.11 * 1.8 = $0.198)
	dec2Cost := cat.CalculateCostMicroUSD(nil, UsageMetrics{
		Model:        "gemini-decision-2",
		ServiceTier:  "priority",
		PromptTokens: 1_000_000,
	})
	if dec2Cost != 198_000 {
		t.Fatalf("expected gemini-decision-2 priority cost 198_000 microUSD ($0.198), got %d", dec2Cost)
	}

	// Verify lyria-4, gemini-3.8-flash-lite-tts, gemini-4-live-translate exist.
	for _, id := range []string{"lyria-4", "gemini-3.8-flash-lite-tts", "gemini-4-live-translate", "gemini-decision-1"} {
		spec := cat.PricingFor(id, nil)
		if spec.ModelID != id {
			t.Fatalf("expected built-in spec for %q, got %+v", id, spec)
		}
	}
}

func TestCalculateCostMicroUSDServiceTierMultipliers(t *testing.T) {
	cat := New()
	// gemini-4-neon: InputPer1M = $3.00, FlexMult = 0.5 ($1.50), PriorityMult = 1.8 ($5.40)
	cases := []struct {
		tier string
		want int64
	}{
		{tier: "", want: 3_000_000},
		{tier: "standard", want: 3_000_000},
		{tier: "on_demand", want: 3_000_000},
		{tier: "ON_DEMAND", want: 3_000_000},
		{tier: "unknown_tier", want: 3_000_000},
		{tier: "flex", want: 1_500_000},
		{tier: "batch", want: 1_500_000},
		{tier: "on_demand_flex", want: 1_500_000},
		{tier: "ON_DEMAND_FLEX", want: 1_500_000},
		{tier: "priority", want: 5_400_000},
		{tier: "on_demand_priority", want: 5_400_000},
		{tier: "ON_DEMAND_PRIORITY", want: 5_400_000},
	}

	for _, tc := range cases {
		got := cat.CalculateCostMicroUSD(nil, UsageMetrics{
			Model:        "gemini-4-neon",
			ServiceTier:  tc.tier,
			PromptTokens: 1_000_000,
		})
		if got != tc.want {
			t.Errorf("CalculateCostMicroUSD(tier=%q) = %d, want %d", tc.tier, got, tc.want)
		}
	}
}
