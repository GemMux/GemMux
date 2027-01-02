package files

import (
	"bytes"
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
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

func TestFilesFailClosedOnEmptyTokenID(t *testing.T) {
	mgr, db := newTestFilesManager(t, 10<<20)

	// 1. Owned file vs empty caller tokenID.
	resOwned, err := mgr.IngestReader("tok-a", "owned.txt", "text/plain", bytes.NewReader([]byte("owned payload")))
	if err != nil {
		t.Fatalf("ingest owned file: %v", err)
	}
	gmuxOwned := resOwned.Name[len("files/"):]

	// 2. Legacy ownerless file (stored token_id == "").
	resLegacy, err := mgr.IngestReader("tok-a", "legacy.txt", "text/plain", bytes.NewReader([]byte("legacy payload")))
	if err != nil {
		t.Fatalf("ingest legacy file: %v", err)
	}
	gmuxLegacy := resLegacy.Name[len("files/"):]
	if _, err := db.Exec(`UPDATE file_entries SET token_id = '' WHERE gmux_id = ?`, gmuxLegacy); err != nil {
		t.Fatalf("clear owner token_id: %v", err)
	}

	cand := scheduler.Candidate{BackendFamily: "aistudio", ProjectID: "p1"}

	// ResolveForTokenCandidateWithModel must fail closed for empty caller or owner token_id.
	if _, err := mgr.ResolveForTokenCandidateWithModel(context.Background(), "", gmuxOwned, cand, "gemini-4-neon"); err == nil {
		t.Fatalf("expected ResolveForTokenCandidateWithModel with empty caller tokenID to fail")
	}
	if _, err := mgr.ResolveForTokenCandidateWithModel(context.Background(), "tok-a", gmuxLegacy, cand, "gemini-4-neon"); err == nil {
		t.Fatalf("expected ResolveForTokenCandidateWithModel on ownerless file to fail")
	}
	if _, err := mgr.ResolveForTokenCandidateWithModel(context.Background(), "", gmuxLegacy, cand, "gemini-4-neon"); err == nil {
		t.Fatalf("expected ResolveForTokenCandidateWithModel with empty caller and owner to fail")
	}

	// DeleteFileForToken must fail closed for empty caller or owner token_id.
	if mgr.DeleteFileForToken(context.Background(), gmuxOwned, "") {
		t.Fatalf("expected DeleteFileForToken with empty caller tokenID to return false")
	}
	if mgr.DeleteFileForToken(context.Background(), gmuxLegacy, "tok-a") {
		t.Fatalf("expected DeleteFileForToken on ownerless file to return false")
	}
	if mgr.DeleteFileForToken(context.Background(), gmuxLegacy, "") {
		t.Fatalf("expected DeleteFileForToken with empty caller and owner to return false")
	}

	// Owned file must still be intact for its owner after failed empty-token deletes.
	okReq := httptest.NewRequest(http.MethodGet, "/v1beta/"+resOwned.Name, nil)
	okRec := httptest.NewRecorder()
	mgr.HandleFileMetadata(okRec, okReq, "tok-a")
	if okRec.Code != http.StatusOK {
		t.Fatalf("expected owned file to remain accessible to owner, got %d", okRec.Code)
	}

	// handleResumableSession must fail closed for empty caller tokenID or ownerless session.
	mgr.sessMu.Lock()
	mgr.sessions["sess-owned"] = &uploadSession{id: "sess-owned", tokenID: "tok-a", lastActive: time.Now().UTC()}
	mgr.sessions["sess-ownerless"] = &uploadSession{id: "sess-ownerless", tokenID: "", lastActive: time.Now().UTC()}
	mgr.sessMu.Unlock()

	for _, tc := range []struct {
		name     string
		uploadID string
		tokenID  string
	}{
		{name: "empty caller on owned session", uploadID: "sess-owned", tokenID: ""},
		{name: "non-empty caller on ownerless session", uploadID: "sess-ownerless", tokenID: "tok-a"},
		{name: "empty caller on ownerless session", uploadID: "sess-ownerless", tokenID: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/upload/v1beta/files?upload_id="+tc.uploadID+"&uploadType=resumable", nil)
			req.Header.Set("X-Goog-Upload-Command", "query")
			rec := httptest.NewRecorder()
			mgr.HandleUpload(rec, req, tc.tokenID)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("expected 404 for %s, got %d: %s", tc.name, rec.Code, rec.Body.String())
			}
		})
	}
}

func startResumableReq(host string, contentLen string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, "/upload/v1beta/files", bytes.NewReader([]byte(`{"file":{"displayName":"a.txt","mimeType":"text/plain"}}`)))
	req.Host = host
	req.Header.Set("X-Goog-Upload-Protocol", "resumable")
	req.Header.Set("X-Goog-Upload-Command", "start")
	req.Header.Set("X-Goog-Upload-Header-Content-Type", "text/plain")
	if contentLen != "" {
		req.Header.Set("X-Goog-Upload-Header-Content-Length", contentLen)
	}
	return req
}

func extractUploadID(t *testing.T, uploadURL string) string {
	t.Helper()
	u, err := url.Parse(uploadURL)
	if err != nil {
		t.Fatalf("parse upload URL %q: %v", uploadURL, err)
	}
	id := u.Query().Get("upload_id")
	if id == "" {
		t.Fatalf("missing upload_id in %q", uploadURL)
	}
	return id
}

func TestResumableSessionCaps(t *testing.T) {
	mgr, _ := newTestFilesManager(t, 10<<20)
	_ = mgr.cfgMgr.Update(func(c *config.Config) error {
		c.Files.MaxTokenResumableSessions = 2
		c.Files.MaxResumableSessions = 3
		return nil
	})

	// 2 sessions for tok-a succeed.
	var firstID string
	for i := 0; i < 2; i++ {
		rec := httptest.NewRecorder()
		mgr.HandleUpload(rec, startResumableReq("127.0.0.1:8080", "100"), "tok-a")
		if rec.Code != http.StatusOK {
			t.Fatalf("session %d for tok-a failed: %d %s", i, rec.Code, rec.Body.String())
		}
		if i == 0 {
			firstID = extractUploadID(t, rec.Header().Get("X-Goog-Upload-URL"))
		}
	}

	// 3rd session for tok-a must be rejected with HTTP 429.
	recOverTok := httptest.NewRecorder()
	mgr.HandleUpload(recOverTok, startResumableReq("127.0.0.1:8080", "100"), "tok-a")
	if recOverTok.Code != http.StatusTooManyRequests {
		t.Fatalf("expected HTTP 429 for per-token cap, got %d: %s", recOverTok.Code, recOverTok.Body.String())
	}

	// 1 session for tok-b succeeds (reaches global cap 3).
	recB1 := httptest.NewRecorder()
	mgr.HandleUpload(recB1, startResumableReq("127.0.0.1:8080", "100"), "tok-b")
	if recB1.Code != http.StatusOK {
		t.Fatalf("first session for tok-b failed: %d %s", recB1.Code, recB1.Body.String())
	}

	// 2nd session for tok-b must be rejected with HTTP 429 (global cap).
	recOverGlobal := httptest.NewRecorder()
	mgr.HandleUpload(recOverGlobal, startResumableReq("127.0.0.1:8080", "100"), "tok-b")
	if recOverGlobal.Code != http.StatusTooManyRequests {
		t.Fatalf("expected HTTP 429 for global cap, got %d: %s", recOverGlobal.Code, recOverGlobal.Body.String())
	}

	// Cancelling first session frees a slot so tok-a can start a new session.
	cancelReq := httptest.NewRequest(http.MethodPut, "/upload/v1beta/files?upload_id="+firstID, nil)
	cancelReq.Header.Set("X-Goog-Upload-Command", "cancel")
	cancelRec := httptest.NewRecorder()
	mgr.HandleUpload(cancelRec, cancelReq, "tok-a")
	if cancelRec.Code != http.StatusOK {
		t.Fatalf("cancel failed: %d", cancelRec.Code)
	}

	recAfterCancel := httptest.NewRecorder()
	mgr.HandleUpload(recAfterCancel, startResumableReq("127.0.0.1:8080", "100"), "tok-a")
	if recAfterCancel.Code != http.StatusOK {
		t.Fatalf("expected session after cancel to succeed, got %d: %s", recAfterCancel.Code, recAfterCancel.Body.String())
	}
}

func TestMaxLocalBytesEnforcedAcrossActiveUnfinalizedSessions(t *testing.T) {
	mgr, _ := newTestFilesManager(t, 1000)

	// Start session A and upload 600 bytes without finalizing.
	recStartA := httptest.NewRecorder()
	mgr.HandleUpload(recStartA, startResumableReq("127.0.0.1:8080", ""), "tok-a")
	if recStartA.Code != http.StatusOK {
		t.Fatalf("start A failed: %d", recStartA.Code)
	}
	idA := extractUploadID(t, recStartA.Header().Get("X-Goog-Upload-URL"))

	chunkA := httptest.NewRequest(http.MethodPut, "/upload/v1beta/files?upload_id="+idA, bytes.NewReader(bytes.Repeat([]byte("a"), 600)))
	chunkA.Header.Set("X-Goog-Upload-Command", "upload")
	chunkA.Header.Set("X-Goog-Upload-Offset", "0")
	recChunkA := httptest.NewRecorder()
	mgr.HandleUpload(recChunkA, chunkA, "tok-a")
	if recChunkA.Code != http.StatusOK {
		t.Fatalf("chunk A failed: %d %s", recChunkA.Code, recChunkA.Body.String())
	}
	if got := mgr.inFlightBytes.Load(); got != 600 {
		t.Fatalf("expected 600 in-flight bytes, got %d", got)
	}

	// Start session B (without declared content length) and try to upload 500 bytes -> 600+500 > 1000 -> 507 and destroyed.
	recStartB := httptest.NewRecorder()
	mgr.HandleUpload(recStartB, startResumableReq("127.0.0.1:8080", ""), "tok-b")
	if recStartB.Code != http.StatusOK {
		t.Fatalf("start B failed: %d", recStartB.Code)
	}
	idB := extractUploadID(t, recStartB.Header().Get("X-Goog-Upload-URL"))

	chunkB := httptest.NewRequest(http.MethodPut, "/upload/v1beta/files?upload_id="+idB, bytes.NewReader(bytes.Repeat([]byte("b"), 500)))
	chunkB.ContentLength = -1 // simulate chunked encoding without Content-Length hint
	chunkB.Header.Set("X-Goog-Upload-Command", "upload")
	chunkB.Header.Set("X-Goog-Upload-Offset", "0")
	recChunkB := httptest.NewRecorder()
	mgr.HandleUpload(recChunkB, chunkB, "tok-b")
	if recChunkB.Code != http.StatusInsufficientStorage {
		t.Fatalf("expected HTTP 507 when active unfinalized bytes exceed MaxLocalBytes, got %d: %s", recChunkB.Code, recChunkB.Body.String())
	}

	// Session B must have been destroyed on quota overflow.
	queryB := httptest.NewRequest(http.MethodPut, "/upload/v1beta/files?upload_id="+idB, nil)
	queryB.Header.Set("X-Goog-Upload-Command", "query")
	recQueryB := httptest.NewRecorder()
	mgr.HandleUpload(recQueryB, queryB, "tok-b")
	if recQueryB.Code != http.StatusNotFound {
		t.Fatalf("expected destroyed session B to return 404, got %d", recQueryB.Code)
	}

	// Finalize session A -> succeeds and clears in-flight bytes.
	finA := httptest.NewRequest(http.MethodPut, "/upload/v1beta/files?upload_id="+idA, nil)
	finA.Header.Set("X-Goog-Upload-Command", "finalize")
	finA.Header.Set("X-Goog-Upload-Offset", "600")
	recFinA := httptest.NewRecorder()
	mgr.HandleUpload(recFinA, finA, "tok-a")
	if recFinA.Code != http.StatusOK {
		t.Fatalf("finalize A failed: %d %s", recFinA.Code, recFinA.Body.String())
	}
	if got := mgr.inFlightBytes.Load(); got != 0 {
		t.Fatalf("expected 0 in-flight bytes after finalize, got %d", got)
	}
}

func TestSafeUploadURLGeneration(t *testing.T) {
	mgr, _ := newTestFilesManager(t, 10<<20)

	// 1. Spoofed Host headers must be rejected with HTTP 400.
	for _, badHost := range []string{
		"evil.com/injected",
		"user:pass@evil.com",
		"evil.com whitespace",
		"evil.com?x=1",
		"evil.com#frag",
		"evil.com:99999",
		"",
	} {
		rec := httptest.NewRecorder()
		mgr.HandleUpload(rec, startResumableReq(badHost, "10"), "tok-a")
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected HTTP 400 for spoofed Host %q, got %d", badHost, rec.Code)
		}
	}

	// 2. X-Forwarded-Proto: https is ignored when trust_proxy_headers is false.
	reqNoTrust := startResumableReq("gateway.local:8080", "10")
	reqNoTrust.Header.Set("X-Forwarded-Proto", "https")
	recNoTrust := httptest.NewRecorder()
	mgr.HandleUpload(recNoTrust, reqNoTrust, "tok-a")
	if recNoTrust.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", recNoTrust.Code, recNoTrust.Body.String())
	}
	gotURL := recNoTrust.Header().Get("X-Goog-Upload-URL")
	if !strings.HasPrefix(gotURL, "http://gateway.local:8080/upload/v1beta/files?") {
		t.Fatalf("expected http scheme when trust_proxy_headers=false, got %q", gotURL)
	}

	// 3. X-Forwarded-Proto: https is honored when trust_proxy_headers is true.
	_ = mgr.cfgMgr.Update(func(c *config.Config) error {
		c.Server.TrustProxyHeaders = true
		return nil
	})
	reqTrust := startResumableReq("gateway.local:8080", "10")
	reqTrust.Header.Set("X-Forwarded-Proto", "https")
	recTrust := httptest.NewRecorder()
	mgr.HandleUpload(recTrust, reqTrust, "tok-a")
	if recTrust.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", recTrust.Code)
	}
	gotTrustURL := recTrust.Header().Get("X-Goog-Upload-URL")
	if !strings.HasPrefix(gotTrustURL, "https://gateway.local:8080/upload/v1beta/files?") {
		t.Fatalf("expected https scheme when trust_proxy_headers=true, got %q", gotTrustURL)
	}

	// 4. server.public_base_url overrides spoofed Host and scheme.
	_ = mgr.cfgMgr.Update(func(c *config.Config) error {
		c.Server.PublicBaseURL = "https://public.gemmux.dev"
		c.Server.TrustProxyHeaders = false
		return nil
	})
	reqPub := startResumableReq("attacker.evil/path", "10")
	recPub := httptest.NewRecorder()
	mgr.HandleUpload(recPub, reqPub, "tok-a")
	if recPub.Code != http.StatusOK {
		t.Fatalf("expected 200 with public_base_url, got %d: %s", recPub.Code, recPub.Body.String())
	}
	gotPubURL := recPub.Header().Get("X-Goog-Upload-URL")
	if !strings.HasPrefix(gotPubURL, "https://public.gemmux.dev/upload/v1beta/files?") {
		t.Fatalf("expected public_base_url prefix, got %q", gotPubURL)
	}
}
