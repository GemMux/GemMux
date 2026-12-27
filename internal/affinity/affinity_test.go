package affinity

import (
	"database/sql"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func TestAffinitySyncPersistenceAndPathParsing(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	store, err := New(db, 1024)
	if err != nil {
		t.Fatalf("new store: %v", err)
	}

	// Synchronous persistence for background Deep Research jobs.
	err = store.PutSync(Record{
		ResourceID:    "v1_deep_research_99",
		ResourceKind:  "interaction",
		BackendFamily: "vertex",
		ChannelID:     "vtx-prod",
		ProjectID:     "gcp-proj-1",
		KeyID:         "vertex-default",
		IsBackground:  true,
		ExpiresAt:     time.Now().UTC().Add(PaidTierRetention),
	})
	if err != nil {
		t.Fatalf("PutSync failed: %v", err)
	}
	store.Close()

	// Simulate gateway restart by constructing a brand new Store over the same SQLite handle.
	store2, err := New(db, 1024)
	if err != nil {
		t.Fatalf("reload store: %v", err)
	}
	defer store2.Close()

	got, ok := store2.Get("v1_deep_research_99")
	if !ok {
		t.Fatalf("expected preloaded interaction after restart")
	}
	if got.ProjectID != "gcp-proj-1" || !got.IsBackground || got.BackendFamily != "vertex" {
		t.Fatalf("unexpected preloaded record: %+v", got)
	}

	// Verify all stateful resource sub-route path patterns.
	cases := []struct {
		path string
		kind string
		id   string
		ok   bool
	}{
		{"/v1beta/interactions/v1_abc", "interaction", "v1_abc", true},
		{"/v1beta/interactions/v1_abc/cancel", "interaction", "v1_abc", true},
		{"/v1beta/interactions/v1_abc:cancel", "interaction", "v1_abc", true},
		{"/v1/interactions/v1_xyz", "interaction", "v1_xyz", true},
		{"/v1beta/interactions/live", "", "", false},
		{"/v1beta/cachedContents/cc_1", "cached_content", "cc_1", true},
		{"/v1beta/batches/b_1:cancel", "batch", "b_1", true},
		{"/v1beta/voices/voice_9", "voice", "voice_9", true},
		{"/v1beta/agents/ag_7", "agent", "ag_7", true},
		{"/v1beta/agents/templates/tpl_2", "agent", "tpl_2", true},
		{"/v1beta/environments/env_5/files", "environment", "env_5", true},
		{"/v1beta/fileSearchStores/fs_3", "file_search_store", "fs_3", true},
	}
	for _, tc := range cases {
		k, id, ok := ParseStatefulResourcePath(tc.path)
		if ok != tc.ok || k != tc.kind || id != tc.id {
			t.Errorf("ParseStatefulResourcePath(%q) = (%q,%q,%v), want (%q,%q,%v)", tc.path, k, id, ok, tc.kind, tc.id, tc.ok)
		}
	}
}
