package aistudio

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/gemmux/gemmux/internal/config"
	"github.com/gemmux/gemmux/internal/upstream/proxy"
)

func TestTransportDoSanitizesForwardHeaders(t *testing.T) {
	tests := []struct {
		name           string
		isOpenAICompat bool
		wantAuthHeader string
		wantAuthValue  string
		wantNoHeader   string
	}{
		{
			name:           "native gemini attaches x-goog-api-key",
			isOpenAICompat: false,
			wantAuthHeader: "X-Goog-Api-Key",
			wantAuthValue:  "upstream-aistudio-key",
			wantNoHeader:   "Authorization",
		},
		{
			name:           "openai compat attaches bearer authorization",
			isOpenAICompat: true,
			wantAuthHeader: "Authorization",
			wantAuthValue:  "Bearer upstream-aistudio-key",
			wantNoHeader:   "X-Goog-Api-Key",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var captured http.Header
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				captured = r.Header.Clone()
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"ok":true}`))
			}))
			defer srv.Close()

			tr := New(proxy.NewPool())
			ch := &config.AIStudioChannel{
				ID:      "aistudio-test",
				BaseURL: srv.URL,
			}
			key := &config.AIStudioKey{
				ID:     "key-1",
				APIKey: "upstream-aistudio-key",
			}

			src := http.Header{
				"Content-Type":        {"application/json"},
				"Accept":              {"text/event-stream", "application/json"},
				"X-Goog-Api-Client":   {"genai-js/1.0.0"},
				"X-Custom-Plugin":     {"enabled"},
				"Cookie":              {"session=secret-cookie"},
				"X-Admin-Secret":      {"super-admin-secret"},
				"X-Goog-User-Project": {"victim-billing-project"},
				"Forwarded":           {"for=192.0.2.60;proto=https"},
				"X-Forwarded-For":     {"203.0.113.10"},
				"X-Forwarded-Host":    {"evil.example"},
				"X-Real-Ip":           {"203.0.113.10"},
				"Authorization":       {"Bearer client-gemmux-token"},
				"X-Goog-Api-Key":      {"client-api-key"},
				"X-Api-Key":           {"client-x-api-key"},
				"Connection":          {"keep-alive, X-Hop-Secret"},
				"X-Hop-Secret":        {"must-not-forward"},
			}
			srcBefore := src.Clone()

			resp, _, err := tr.Do(
				context.Background(),
				ch,
				key,
				http.MethodPost,
				"/v1beta/models/gemini-2.5-flash:generateContent",
				"",
				src,
				[]byte(`{"contents":[]}`),
				tc.isOpenAICompat,
			)
			if err != nil {
				t.Fatalf("Transport.Do: %v", err)
			}
			defer resp.Body.Close()
			_, _ = io.Copy(io.Discard, resp.Body)

			// Verify caller header map was not mutated.
			if !reflect.DeepEqual(src, srcBefore) {
				t.Fatalf("caller headers mutated:\ngot:  %#v\nwant: %#v", src, srcBefore)
			}

			// Verify blocked headers were stripped.
			for _, blocked := range []string{
				"Cookie",
				"X-Admin-Secret",
				"X-Goog-User-Project",
				"Forwarded",
				"X-Forwarded-For",
				"X-Forwarded-Host",
				"X-Real-Ip",
				"X-Api-Key",
				"X-Hop-Secret",
				tc.wantNoHeader,
			} {
				if vals := captured.Values(blocked); len(vals) > 0 {
					t.Errorf("blocked header %q leaked upstream with values %v", blocked, vals)
				}
			}

			// Verify upstream credentials were attached.
			if got := captured.Get(tc.wantAuthHeader); got != tc.wantAuthValue {
				t.Errorf("header %q = %q, want %q", tc.wantAuthHeader, got, tc.wantAuthValue)
			}

			// Verify safe headers and repeated values were preserved.
			if got := captured.Get("Content-Type"); got != "application/json" {
				t.Errorf("Content-Type = %q, want application/json", got)
			}
			if got := captured.Values("Accept"); !reflect.DeepEqual(got, []string{"text/event-stream", "application/json"}) {
				t.Errorf("Accept = %v, want [text/event-stream application/json]", got)
			}
			if got := captured.Get("X-Goog-Api-Client"); got != "genai-js/1.0.0" {
				t.Errorf("X-Goog-Api-Client = %q, want genai-js/1.0.0", got)
			}
			if got := captured.Get("X-Custom-Plugin"); got != "enabled" {
				t.Errorf("X-Custom-Plugin = %q, want enabled", got)
			}
		})
	}
}
