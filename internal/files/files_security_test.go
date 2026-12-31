package files

import (
	"bytes"
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/gemmux/gemmux/internal/config"
	"github.com/gemmux/gemmux/internal/scheduler"
	"github.com/gemmux/gemmux/internal/upstream/proxy"
	"github.com/gemmux/gemmux/internal/upstream/vertex"
)

func newTestFilesManager(t *testing.T, maxLocalBytes int64) (*Manager, *sql.DB) {
	t.Helper()
	dir := t.TempDir()
	cfgMgr, err := config.LoadOrCreate(filepath.Join(dir, "config.yaml"))
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	t.Cleanup(func() { _ = cfgMgr.Close() })
	_ = cfgMgr.Update(func(c *config.Config) error {
		c.Files.TempDir = filepath.Join(dir, "files")
		c.Files.MaxLocalBytes = maxLocalBytes
		c.Files.MaxFileBytes = 10 << 20
		return nil
	})
	db, err := sql.Open("sqlite", filepath.Join(dir, "files.db")+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(2000)")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	// Reproduce production single-connection SQLite pool.
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })

	pool := proxy.NewPool()
	mgr, err := New(cfgMgr, db, pool, vertex.New(pool))
	if err != nil {
		t.Fatalf("init files manager: %v", err)
	}
	t.Cleanup(mgr.Close)
	return mgr, db
}

func TestEnsureLocalCapacityNoSQLiteDeadlock(t *testing.T) {
	// Small maxLocalBytes so the second ingest crosses the 85% high watermark and triggers LRU eviction.
	mgr, db := newTestFilesManager(t, 1024)

	payload1 := bytes.Repeat([]byte("a"), 900)
	res1, err := mgr.IngestReader("tok-a", "a.txt", "text/plain", bytes.NewReader(payload1))
	if err != nil {
		t.Fatalf("ingest first file: %v", err)
	}
	gmuxID1 := res1.Name[len("files/"):]

	// Mark file 1 as already pushed upstream so ensureLocalCapacity selects it for local eviction.
	_, err = db.Exec(
		`INSERT INTO file_upstream_maps (gmux_id, target_key, backend_family, channel_id, upstream_uri, remote_ref, size_bytes, created_at, expires_at)
		 VALUES (?, 'ais:proj-1', 'aistudio', 'ch-1', 'https://generativelanguage.googleapis.com/v1beta/files/up1', 'files/up1', 900, ?, ?)`,
		gmuxID1, time.Now().UTC().Unix(), time.Now().UTC().Add(time.Hour).Unix(),
	)
	if err != nil {
		t.Fatalf("seed upstream map: %v", err)
	}

	done := make(chan error, 1)
	go func() {
		payload2 := bytes.Repeat([]byte("b"), 400)
		_, ingErr := mgr.IngestReader("tok-a", "b.txt", "text/plain", bytes.NewReader(payload2))
		done <- ingErr
	}()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("second ingest failed during eviction: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("deadlock detected in ensureLocalCapacity on SetMaxOpenConns(1) SQLite pool")
	}

	var evicted int
	if err := db.QueryRow(`SELECT local_evicted FROM file_entries WHERE gmux_id = ?`, gmuxID1).Scan(&evicted); err != nil {
		t.Fatalf("query evicted flag: %v", err)
	}
	if evicted != 1 {
		t.Fatalf("expected file 1 to be evicted, got local_evicted=%d", evicted)
	}
}

func TestFilesMultiTenantIsolation(t *testing.T) {
	mgr, _ := newTestFilesManager(t, 10<<20)

	content := []byte("shared secret document text for tenant isolation check")
	resA, err := mgr.IngestReader("tok-a", "docA.txt", "text/plain", bytes.NewReader(content))
	if err != nil {
		t.Fatalf("tenant A ingest: %v", err)
	}
	resB, err := mgr.IngestReader("tok-b", "docB.txt", "text/plain", bytes.NewReader(content))
	if err != nil {
		t.Fatalf("tenant B ingest: %v", err)
	}
	if resA.Name == resB.Name {
		t.Fatalf("cross-tenant SHA-256 deduplication leaked tenant A gmux_id %q to tenant B", resA.Name)
	}

	// Tenant B must not GET or DELETE Tenant A's file.
	getReq := httptest.NewRequest(http.MethodGet, "/v1beta/"+resA.Name, nil)
	getRec := httptest.NewRecorder()
	mgr.HandleFileMetadata(getRec, getReq, "tok-b")
	if getRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for cross-tenant file GET, got %d", getRec.Code)
	}

	delReq := httptest.NewRequest(http.MethodDelete, "/v1beta/"+resA.Name, nil)
	delRec := httptest.NewRecorder()
	mgr.HandleFileMetadata(delRec, delReq, "tok-b")
	if delRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for cross-tenant file DELETE, got %d", delRec.Code)
	}

	// Tenant B must not resolve Tenant A's file for upstream inference.
	gmuxIDA := resA.Name[len("files/"):]
	_, err = mgr.ResolveForTokenCandidateWithModel(context.Background(), "tok-b", gmuxIDA, scheduler.Candidate{
		BackendFamily: "aistudio",
		ProjectID:     "p1",
	}, "gemini-4-neon")
	if err == nil {
		t.Fatalf("expected cross-tenant ResolveForTokenCandidateWithModel to fail")
	}

	// Tenant A still owns and can GET its file.
	okReq := httptest.NewRequest(http.MethodGet, "/v1beta/"+resA.Name, nil)
	okRec := httptest.NewRecorder()
	mgr.HandleFileMetadata(okRec, okReq, "tok-a")
	if okRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for owning tenant file GET, got %d", okRec.Code)
	}
}

func TestValidateUpstreamUploadURL(t *testing.T) {
	if err := validateUpstreamUploadURL("https://generativelanguage.googleapis.com/upload/v1beta/files", "https://upload.googleapis.com/upload/v1beta/files?upload_id=abc"); err != nil {
		t.Fatalf("expected official googleapis subdomain upload URL to pass, got %v", err)
	}
	if err := validateUpstreamUploadURL("https://generativelanguage.googleapis.com/upload/v1beta/files", "http://169.254.169.254/latest/meta-data/"); err == nil {
		t.Fatalf("expected metadata SSRF upload URL to be rejected")
	}
	if err := validateUpstreamUploadURL("https://generativelanguage.googleapis.com/upload/v1beta/files", "https://user:pass@generativelanguage.googleapis.com/upload"); err == nil {
		t.Fatalf("expected upload URL with embedded credentials to be rejected")
	}
}
