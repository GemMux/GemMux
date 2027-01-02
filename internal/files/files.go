// Package files implements GemMux's hardened Store-and-Forward bridge for
// /upload/v1beta/files and /v1beta/files/*:
//   - Google resumable upload termination with 30-min abandoned chunk reaper
//   - First-chunk 4KB magic-byte & official Gemini MIME allowlist enforcement
//   - Streaming SHA-256 content deduplication
//   - Local disk dual-watermark LRU eviction (evicting already-pushed copies first)
//   - singleflight.Group lazy streaming upload (< 8 MB RAM via io.Pipe) to
//     AI Studio Files (with 20GB overflow failover) or Vertex GCS (with mimeType backfill)
//   - Active 48h GCS/AI Studio GC (compatible with minimal-privilege SAs) + startup Lifecycle probe
package files

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"golang.org/x/sync/singleflight"

	"github.com/gemmux/gemmux/internal/config"
	"github.com/gemmux/gemmux/internal/scheduler"
	"github.com/gemmux/gemmux/internal/upstream/aistudio"
	"github.com/gemmux/gemmux/internal/upstream/proxy"
	"github.com/gemmux/gemmux/internal/upstream/vertex"
	"github.com/gemmux/gemmux-sdk/resumable"
	"github.com/gemmux/gemmux-sdk/vertexnorm"
)

var (
	// ErrStorageQuotaExceeded indicates local disk or GCS active cap is full.
	ErrStorageQuotaExceeded = errors.New("storage quota exceeded")
	// ErrProjectStorageFull signals AI Studio's 20GB/project cap was hit so scheduler can rotate keys.
	ErrProjectStorageFull = errors.New("upstream AI Studio project 20GB file storage full")
	// ErrFileTooLarge signals a single file exceeds configured max_file_bytes or max_pdf_bytes.
	ErrFileTooLarge = errors.New("file exceeds maximum allowed size")
)

// FileEntry summarizes one staged virtual file for Admin telemetry.
type FileEntry struct {
	GmuxID         string    `json:"gmux_id"`
	TokenID        string    `json:"token_id"`
	DisplayName    string    `json:"display_name"`
	MIMEType       string    `json:"mime_type"`
	SizeBytes      int64     `json:"size_bytes"`
	SHA256Hex      string    `json:"sha256_hex"`
	LocalEvicted   bool      `json:"local_evicted"`
	UpstreamCount  int       `json:"upstream_count"`
	CreatedAt      time.Time `json:"created_at"`
	ExpiresAt      time.Time `json:"expires_at"`
}

// GCSLifecycleWarning reports missing bucket lifecycle rules detected at startup.
type GCSLifecycleWarning struct {
	ChannelID string `json:"channel_id"`
	Bucket    string `json:"bucket"`
	Message   string `json:"message"`
	Command   string `json:"gcloud_command"`
}

type uploadSession struct {
	mu           sync.Mutex
	id           string
	tokenID      string
	displayName  string
	declaredMIME string
	verifiedMIME string
	magicChecked bool
	expectedSize int64
	received     int64
	trackedBytes int64
	tempPath     string
	file         *os.File
	hasher       hashWriter
	lastActive   time.Time
}

type hashWriter struct {
	h io.Writer
}

// Manager orchestrates local file staging, deduplication, lazy upstream upload, and GC.
type Manager struct {
	cfgMgr    *config.Manager
	db        *sql.DB
	proxyPool *proxy.Pool
	vtxTrans  *vertex.Transport

	sessMu        sync.Mutex
	sessions      map[string]*uploadSession
	inFlightBytes atomic.Int64

	sfGroup singleflight.Group

	warnMu            sync.RWMutex
	lifecycleWarnings []GCSLifecycleWarning

	stopCh chan struct{}
	wg     sync.WaitGroup
}

// New initializes SQLite file tables, creates the temp directory, and starts background GC workers.
func New(cfgMgr *config.Manager, db *sql.DB, pool *proxy.Pool, vtx *vertex.Transport) (*Manager, error) {
	tempDir := cfgMgr.Get().Files.TempDir
	if err := os.MkdirAll(tempDir, 0o750); err != nil {
		return nil, fmt.Errorf("mkdir files temp_dir: %w", err)
	}
	m := &Manager{
		cfgMgr:    cfgMgr,
		db:        db,
		proxyPool: pool,
		vtxTrans:  vtx,
		sessions:  make(map[string]*uploadSession),
		stopCh:    make(chan struct{}),
	}
	if err := m.migrate(); err != nil {
		return nil, err
	}
	m.wg.Add(1)
	go m.reaperLoop()
	return m, nil
}

func (m *Manager) migrate() error {
	const ddl = `
CREATE TABLE IF NOT EXISTS file_entries (
	gmux_id TEXT PRIMARY KEY,
	token_id TEXT NOT NULL,
	display_name TEXT NOT NULL DEFAULT '',
	mime_type TEXT NOT NULL,
	size_bytes INTEGER NOT NULL,
	sha256_hex TEXT NOT NULL,
	local_path TEXT NOT NULL,
	local_evicted INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL,
	expires_at INTEGER NOT NULL,
	last_accessed_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_file_entries_sha256 ON file_entries(sha256_hex, expires_at);
CREATE INDEX IF NOT EXISTS idx_file_entries_exp ON file_entries(expires_at);

CREATE TABLE IF NOT EXISTS file_upstream_maps (
	gmux_id TEXT NOT NULL,
	target_key TEXT NOT NULL,
	backend_family TEXT NOT NULL,
	channel_id TEXT NOT NULL,
	upstream_uri TEXT NOT NULL,
	remote_ref TEXT NOT NULL DEFAULT '',
	size_bytes INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL,
	expires_at INTEGER NOT NULL,
	PRIMARY KEY (gmux_id, target_key)
);
CREATE INDEX IF NOT EXISTS idx_file_upstream_exp ON file_upstream_maps(expires_at);
`
	_, err := m.db.Exec(ddl)
	return err
}

// Close stops the background GC reaper cleanly.
func (m *Manager) Close() {
	select {
	case <-m.stopCh:
	default:
		close(m.stopCh)
	}
	m.wg.Wait()
}

// IngestReader streams an arbitrary reader (e.g. >14 MiB Whisper audio) through magic-byte
// verification, size caps, SHA-256 deduplication, and local staging, returning a virtual FileResource.
func (m *Manager) IngestReader(tokenID, displayName, declaredMIME string, r io.Reader) (resumable.FileResource, error) {
	cfg := m.cfgMgr.Get().Files
	if err := m.ensureLocalCapacity(cfg, 0); err != nil {
		return resumable.FileResource{}, err
	}

	tmpFile, err := os.CreateTemp(cfg.TempDir, "ingest-*.part")
	if err != nil {
		return resumable.FileResource{}, err
	}
	tmpPath := tmpFile.Name()
	cleanupTmp := true
	defer func() {
		_ = tmpFile.Close()
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	// Read first 4KB for magic-byte + official MIME allowlist validation.
	headBuf := make([]byte, 4096)
	nHead, readErr := io.ReadFull(r, headBuf)
	if readErr != nil && readErr != io.EOF && readErr != io.ErrUnexpectedEOF {
		return resumable.FileResource{}, readErr
	}
	headBuf = headBuf[:nHead]

	verifiedMIME, err := resumable.ValidateMagicAndMIME(declaredMIME, headBuf)
	if err != nil {
		return resumable.FileResource{}, err
	}

	maxSize := cfg.MaxFileBytes
	if verifiedMIME == "application/pdf" && cfg.MaxPDFBytes > 0 && cfg.MaxPDFBytes < maxSize {
		maxSize = cfg.MaxPDFBytes
	}

	h := sha256.New()
	mw := io.MultiWriter(tmpFile, h)
	var totalBytes int64
	var trackedBytes int64
	defer func() {
		if trackedBytes > 0 {
			m.inFlightBytes.Add(-trackedBytes)
		}
	}()
	if nHead > 0 {
		if int64(nHead) > maxSize {
			return resumable.FileResource{}, fmt.Errorf("%w: %d > %d bytes", ErrFileTooLarge, nHead, maxSize)
		}
		if err := m.ensureLocalCapacity(cfg, int64(nHead)); err != nil {
			return resumable.FileResource{}, err
		}
		if _, err := mw.Write(headBuf); err != nil {
			return resumable.FileResource{}, err
		}
		totalBytes += int64(nHead)
		trackedBytes += int64(nHead)
		m.inFlightBytes.Add(int64(nHead))
	}
	if readErr != io.EOF && readErr != io.ErrUnexpectedEOF {
		limited := io.LimitReader(r, maxSize-totalBytes+1)
		buf := make([]byte, 64*1024)
		for {
			nr, rErr := limited.Read(buf)
			if nr > 0 {
				if totalBytes+int64(nr) > maxSize {
					return resumable.FileResource{}, fmt.Errorf("%w: %d > %d bytes", ErrFileTooLarge, totalBytes+int64(nr), maxSize)
				}
				if err := m.ensureLocalCapacity(cfg, int64(nr)); err != nil {
					return resumable.FileResource{}, err
				}
				if _, wErr := mw.Write(buf[:nr]); wErr != nil {
					return resumable.FileResource{}, wErr
				}
				totalBytes += int64(nr)
				trackedBytes += int64(nr)
				m.inFlightBytes.Add(int64(nr))
			}
			if rErr == io.EOF {
				break
			}
			if rErr != nil {
				return resumable.FileResource{}, rErr
			}
		}
	}
	if totalBytes > maxSize {
		return resumable.FileResource{}, fmt.Errorf("%w: %d > %d bytes", ErrFileTooLarge, totalBytes, maxSize)
	}
	if err := m.ensureLocalCapacity(cfg, 0); err != nil {
		return resumable.FileResource{}, err
	}
	if err := tmpFile.Close(); err != nil {
		return resumable.FileResource{}, err
	}

	shaHex := hex.EncodeToString(h.Sum(nil))
	res, err := m.commitStagedFile(tokenID, displayName, verifiedMIME, totalBytes, shaHex, tmpPath)
	if err != nil {
		return resumable.FileResource{}, err
	}
	cleanupTmp = false
	return res, nil
}

// HandleUpload implements POST/PUT /upload/v1beta/files (resumable & single-shot).
func (m *Manager) HandleUpload(w http.ResponseWriter, r *http.Request, tokenID string) {
	cmd := resumable.ParseCommand(r)

	// 1. Start a resumable upload session.
	if cmd.Protocol == "resumable" && cmd.Start && !cmd.Upload {
		var meta struct {
			File struct {
				DisplayName string `json:"displayName"`
				MIMEType    string `json:"mimeType"`
			} `json:"file"`
		}
		if r.Body != nil {
			body, _ := io.ReadAll(io.LimitReader(r.Body, 64<<10))
			_ = json.Unmarshal(body, &meta)
		}
		declMIME := cmd.ContentType
		if declMIME == "" || declMIME == "application/json" {
			declMIME = meta.File.MIMEType
		}

		fullCfg := m.cfgMgr.Get()
		cfg := fullCfg.Files
		if cmd.ContentLength > cfg.MaxFileBytes {
			writeFileErr(w, http.StatusRequestEntityTooLarge, "file exceeds configured max_file_bytes")
			return
		}
		if err := m.ensureLocalCapacity(cfg, cmd.ContentLength); err != nil {
			writeFileErr(w, http.StatusInsufficientStorage, err.Error())
			return
		}

		sessID := strings.ReplaceAll(uuid.NewString(), "-", "")
		uploadURL, urlErr := buildUploadURL(fullCfg.Server, r, sessID)
		if urlErr != nil {
			writeFileErr(w, http.StatusBadRequest, urlErr.Error())
			return
		}

		if err := m.checkSessionCaps(cfg, tokenID); err != nil {
			writeFileErr(w, http.StatusTooManyRequests, err.Error())
			return
		}

		tmpFile, err := os.CreateTemp(cfg.TempDir, "resumable-"+sessID+"-*.part")
		if err != nil {
			writeFileErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		sess := &uploadSession{
			id:           sessID,
			tokenID:      tokenID,
			displayName:  meta.File.DisplayName,
			declaredMIME: declMIME,
			expectedSize: cmd.ContentLength,
			tempPath:     tmpFile.Name(),
			file:         tmpFile,
			hasher:       hashWriter{h: sha256.New()},
			lastActive:   time.Now().UTC(),
		}
		m.sessMu.Lock()
		if capErr := m.checkSessionCapsLocked(cfg, tokenID); capErr != nil {
			m.sessMu.Unlock()
			_ = tmpFile.Close()
			_ = os.Remove(sess.tempPath)
			writeFileErr(w, http.StatusTooManyRequests, capErr.Error())
			return
		}
		m.sessions[sessID] = sess
		m.sessMu.Unlock()

		resumable.WriteStartResponse(w, uploadURL)
		return
	}

	// 2. Resumable chunk upload / query / cancel / finalize.
	if uploadID := strings.TrimSpace(r.URL.Query().Get("upload_id")); uploadID != "" {
		m.handleResumableSession(w, r, tokenID, uploadID, cmd)
		return
	}

	// 3. Single-shot upload (media/raw or start+upload+finalize in one call).
	displayName := r.URL.Query().Get("display_name")
	res, err := m.IngestReader(tokenID, displayName, cmd.ContentType, r.Body)
	if err != nil {
		status := http.StatusBadRequest
		switch {
		case errors.Is(err, resumable.ErrUnsupportedMIME), errors.Is(err, resumable.ErrMIMESpoofing):
			status = http.StatusUnsupportedMediaType
		case errors.Is(err, ErrFileTooLarge):
			status = http.StatusRequestEntityTooLarge
		case errors.Is(err, ErrStorageQuotaExceeded):
			status = http.StatusInsufficientStorage
		}
		writeFileErr(w, status, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Goog-Upload-Status", "final")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(resumable.MarshalFileEnvelope(res))
}

func (m *Manager) handleResumableSession(w http.ResponseWriter, r *http.Request, tokenID, uploadID string, cmd resumable.Command) {
	m.sessMu.Lock()
	sess, ok := m.sessions[uploadID]
	m.sessMu.Unlock()
	if !ok || (tokenID != "" && sess.tokenID != "" && sess.tokenID != tokenID) {
		writeFileErr(w, http.StatusNotFound, "resumable upload session not found or expired")
		return
	}

	sess.mu.Lock()
	defer sess.mu.Unlock()
	sess.lastActive = time.Now().UTC()

	if cmd.Query {
		resumable.WriteProgressResponse(w, sess.received, "active")
		return
	}
	if cmd.Cancel {
		m.destroySessionLocked(sess)
		resumable.WriteProgressResponse(w, 0, "cancelled")
		return
	}
	if cmd.Upload {
		if cmd.Offset != sess.received {
			writeFileErr(w, http.StatusConflict, fmt.Sprintf("offset mismatch: got %d, expected %d", cmd.Offset, sess.received))
			return
		}
		cfg := m.cfgMgr.Get().Files
		incomingHint := r.ContentLength
		if incomingHint < 0 {
			incomingHint = 0
		}
		if err := m.ensureLocalCapacity(cfg, incomingHint); err != nil {
			m.destroySessionLocked(sess)
			writeFileErr(w, http.StatusInsufficientStorage, err.Error())
			return
		}
		chunkReader := r.Body

		// First-chunk 4KB magic-byte + MIME allowlist validation!
		if !sess.magicChecked {
			head := make([]byte, 4096)
			n, err := io.ReadFull(chunkReader, head)
			if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
				writeFileErr(w, http.StatusBadRequest, err.Error())
				return
			}
			head = head[:n]
			verified, vErr := resumable.ValidateMagicAndMIME(sess.declaredMIME, head)
			if vErr != nil {
				m.destroySessionLocked(sess)
				writeFileErr(w, http.StatusUnsupportedMediaType, vErr.Error())
				return
			}
			sess.verifiedMIME = verified
			sess.magicChecked = true
			if n > 0 {
				if capErr := m.ensureLocalCapacity(cfg, int64(n)); capErr != nil {
					m.destroySessionLocked(sess)
					writeFileErr(w, http.StatusInsufficientStorage, capErr.Error())
					return
				}
				if _, wErr := io.MultiWriter(sess.file, sess.hasher.h).Write(head); wErr != nil {
					writeFileErr(w, http.StatusInternalServerError, wErr.Error())
					return
				}
				sess.received += int64(n)
				sess.trackedBytes += int64(n)
				m.inFlightBytes.Add(int64(n))
			}
			if err == io.EOF || err == io.ErrUnexpectedEOF {
				chunkReader = nil
			}
		}

		maxSize := cfg.MaxFileBytes
		if sess.verifiedMIME == "application/pdf" && cfg.MaxPDFBytes > 0 && cfg.MaxPDFBytes < maxSize {
			maxSize = cfg.MaxPDFBytes
		}
		if sess.received > maxSize {
			m.destroySessionLocked(sess)
			writeFileErr(w, http.StatusRequestEntityTooLarge, "file exceeds maximum allowed size")
			return
		}

		if chunkReader != nil {
			mw := io.MultiWriter(sess.file, sess.hasher.h)
			limited := io.LimitReader(chunkReader, maxSize-sess.received+1)
			buf := make([]byte, 64*1024)
			for {
				nr, rErr := limited.Read(buf)
				if nr > 0 {
					if sess.received+int64(nr) > maxSize {
						m.destroySessionLocked(sess)
						writeFileErr(w, http.StatusRequestEntityTooLarge, "file exceeds maximum allowed size")
						return
					}
					if capErr := m.ensureLocalCapacity(cfg, int64(nr)); capErr != nil {
						m.destroySessionLocked(sess)
						writeFileErr(w, http.StatusInsufficientStorage, capErr.Error())
						return
					}
					if _, wErr := mw.Write(buf[:nr]); wErr != nil {
						writeFileErr(w, http.StatusInternalServerError, wErr.Error())
						return
					}
					sess.received += int64(nr)
					sess.trackedBytes += int64(nr)
					m.inFlightBytes.Add(int64(nr))
				}
				if rErr == io.EOF {
					break
				}
				if rErr != nil {
					writeFileErr(w, http.StatusInternalServerError, rErr.Error())
					return
				}
			}
		}
	}

	if !cmd.Finalize {
		resumable.WriteProgressResponse(w, sess.received, "active")
		return
	}

	// Finalize session -> commit staged file with SHA-256 deduplication!
	_ = sess.file.Close()
	shaHex := hex.EncodeToString(sess.hasher.h.(interface{ Sum([]byte) []byte }).Sum(nil))
	verifiedMIME := sess.verifiedMIME
	if verifiedMIME == "" {
		verifiedMIME = sess.declaredMIME
		if verifiedMIME == "" {
			verifiedMIME = "application/octet-stream"
		}
	}

	m.sessMu.Lock()
	delete(m.sessions, sess.id)
	m.sessMu.Unlock()

	res, err := m.commitStagedFile(sess.tokenID, sess.displayName, verifiedMIME, sess.received, shaHex, sess.tempPath)
	if sess.trackedBytes > 0 {
		m.inFlightBytes.Add(-sess.trackedBytes)
		sess.trackedBytes = 0
	}
	if err != nil {
		_ = os.Remove(sess.tempPath)
		writeFileErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Goog-Upload-Status", "final")
	w.Header().Set("X-Goog-Upload-Size-Received", strconv.FormatInt(sess.received, 10))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(resumable.MarshalFileEnvelope(res))
}

func (m *Manager) destroySessionLocked(sess *uploadSession) {
	m.sessMu.Lock()
	delete(m.sessions, sess.id)
	m.sessMu.Unlock()
	if sess.trackedBytes > 0 {
		m.inFlightBytes.Add(-sess.trackedBytes)
		sess.trackedBytes = 0
	}
	if sess.file != nil {
		_ = sess.file.Close()
	}
	if sess.tempPath != "" {
		_ = os.Remove(sess.tempPath)
	}
}

const (
	defaultMaxResumableSessions      = 64
	defaultMaxTokenResumableSessions = 8
)

func (m *Manager) checkSessionCaps(cfg config.FilesConfig, tokenID string) error {
	m.sessMu.Lock()
	defer m.sessMu.Unlock()
	return m.checkSessionCapsLocked(cfg, tokenID)
}

func (m *Manager) checkSessionCapsLocked(cfg config.FilesConfig, tokenID string) error {
	maxGlobal := cfg.MaxResumableSessions
	if maxGlobal <= 0 {
		maxGlobal = defaultMaxResumableSessions
	}
	maxPerToken := cfg.MaxTokenResumableSessions
	if maxPerToken <= 0 {
		maxPerToken = defaultMaxTokenResumableSessions
	}
	if len(m.sessions) >= maxGlobal {
		return fmt.Errorf("active resumable upload session limit (%d) reached", maxGlobal)
	}
	if tokenID != "" {
		var tokCount int
		for _, s := range m.sessions {
			if s.tokenID == tokenID {
				tokCount++
			}
		}
		if tokCount >= maxPerToken {
			return fmt.Errorf("per-token resumable upload session limit (%d) reached", maxPerToken)
		}
	}
	return nil
}

func buildUploadURL(srvCfg config.ServerConfig, r *http.Request, sessID string) (string, error) {
	if base := strings.TrimSpace(srvCfg.PublicBaseURL); base != "" {
		u, err := url.Parse(base)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
			return "", errors.New("invalid server.public_base_url configuration")
		}
		return fmt.Sprintf("%s/upload/v1beta/files?upload_id=%s&uploadType=resumable",
			strings.TrimRight(base, "/"), url.QueryEscape(sessID)), nil
	}

	host, err := validateRequestHost(r.Host)
	if err != nil {
		return "", err
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	} else if srvCfg.TrustProxyHeaders && strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https") {
		scheme = "https"
	}
	return fmt.Sprintf("%s://%s/upload/v1beta/files?upload_id=%s&uploadType=resumable",
		scheme, host, url.QueryEscape(sessID)), nil
}

// validateRequestHost strictly validates r.Host as host[:port] with no path,
// query, fragment, whitespace, control characters, or userinfo.
func validateRequestHost(raw string) (string, error) {
	if raw == "" {
		return "", errors.New("missing Host header")
	}
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if c <= 0x20 || c >= 0x7f || c == '/' || c == '\\' || c == '@' || c == '?' || c == '#' {
			return "", errors.New("invalid Host header")
		}
	}
	var hostname string
	if h, port, err := net.SplitHostPort(raw); err == nil {
		if h == "" || port == "" {
			return "", errors.New("invalid Host header")
		}
		p, pErr := strconv.Atoi(port)
		if pErr != nil || p < 1 || p > 65535 {
			return "", errors.New("invalid Host header port")
		}
		hostname = h
	} else if strings.HasPrefix(raw, "[") && strings.HasSuffix(raw, "]") {
		hostname = raw[1 : len(raw)-1]
		if net.ParseIP(hostname) == nil {
			return "", errors.New("invalid Host header IPv6 literal")
		}
		return raw, nil
	} else if strings.Contains(raw, ":") {
		return "", errors.New("invalid Host header")
	} else {
		hostname = raw
	}

	if net.ParseIP(hostname) != nil {
		return raw, nil
	}
	if strings.HasPrefix(hostname, ".") || strings.HasSuffix(hostname, ".") || strings.Contains(hostname, "..") {
		return "", errors.New("invalid Host header")
	}
	for i := 0; i < len(hostname); i++ {
		c := hostname[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if !isAlphaNum && c != '-' && c != '.' {
			return "", errors.New("invalid Host header")
		}
	}
	return raw, nil
}

func (m *Manager) commitStagedFile(tokenID, displayName, mimeType string, sizeBytes int64, shaHex, tempPath string) (resumable.FileResource, error) {
	now := time.Now().UTC()
	cfg := m.cfgMgr.Get().Files
	exp := now.Add(time.Duration(cfg.RetentionHours) * time.Hour)

	// SHA-256 content-addressable deduplication scoped strictly to the owning token_id
	// so multi-tenant uploads never cross-expose virtual file IDs.
	var existingID, existingPath, existingMIME string
	var existingCreated, existingExp int64
	err := m.db.QueryRow(
		`SELECT gmux_id, local_path, mime_type, created_at, expires_at
		 FROM file_entries
		 WHERE sha256_hex = ? AND token_id = ? AND expires_at > ? AND local_evicted = 0
		 ORDER BY expires_at DESC LIMIT 1`,
		shaHex, tokenID, now.Unix(),
	).Scan(&existingID, &existingPath, &existingMIME, &existingCreated, &existingExp)
	if err == nil && existingID != "" {
		if _, statErr := os.Stat(existingPath); statErr == nil {
			_ = os.Remove(tempPath)
			_, _ = m.db.Exec(`UPDATE file_entries SET last_accessed_at = ?, expires_at = MAX(expires_at, ?) WHERE gmux_id = ?`,
				now.Unix(), exp.Unix(), existingID)
			return resumable.BuildFileResource(existingID, displayName, existingMIME, sizeBytes, shaHex,
				time.Unix(existingCreated, 0).UTC(), exp), nil
		}
	}

	gmuxID := "gmux_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:20]
	finalPath := filepath.Join(cfg.TempDir, gmuxID+".bin")
	if err := os.Rename(tempPath, finalPath); err != nil {
		return resumable.FileResource{}, err
	}

	_, err = m.db.Exec(
		`INSERT INTO file_entries (gmux_id, token_id, display_name, mime_type, size_bytes, sha256_hex, local_path, local_evicted, created_at, expires_at, last_accessed_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?)`,
		gmuxID, tokenID, displayName, mimeType, sizeBytes, shaHex, finalPath, now.Unix(), exp.Unix(), now.Unix(),
	)
	if err != nil {
		_ = os.Remove(finalPath)
		return resumable.FileResource{}, err
	}
	return resumable.BuildFileResource(gmuxID, displayName, mimeType, sizeBytes, shaHex, now, exp), nil
}

// HandleFileMetadata serves GET /v1beta/files, GET /v1beta/files/{id}, DELETE /v1beta/files/{id}.
func (m *Manager) HandleFileMetadata(w http.ResponseWriter, r *http.Request, tokenID string) {
	rest := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, "/v1beta/files"), "/v1/files")
	rest = strings.Trim(rest, "/")

	if rest == "" && r.Method == http.MethodGet {
		rows, err := m.db.Query(
			`SELECT gmux_id, display_name, mime_type, size_bytes, sha256_hex, created_at, expires_at
			 FROM file_entries WHERE token_id = ? AND expires_at > ? ORDER BY created_at DESC LIMIT 100`,
			tokenID, time.Now().UTC().Unix(),
		)
		if err != nil {
			writeFileErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		defer rows.Close()
		list := make([]resumable.FileResource, 0)
		for rows.Next() {
			var id, dn, mt, sha string
			var sz, ct, exp int64
			if rows.Scan(&id, &dn, &mt, &sz, &sha, &ct, &exp) == nil {
				list = append(list, resumable.BuildFileResource(id, dn, mt, sz, sha, time.Unix(ct, 0).UTC(), time.Unix(exp, 0).UTC()))
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"files": list})
		return
	}

	gmuxID := strings.TrimPrefix(rest, "files/")
	switch r.Method {
	case http.MethodGet:
		var dn, mt, sha string
		var sz, ct, exp int64
		err := m.db.QueryRow(
			`SELECT display_name, mime_type, size_bytes, sha256_hex, created_at, expires_at
			 FROM file_entries WHERE gmux_id = ? AND token_id = ? AND expires_at > ?`,
			gmuxID, tokenID, time.Now().UTC().Unix(),
		).Scan(&dn, &mt, &sz, &sha, &ct, &exp)
		if err != nil {
			writeFileErr(w, http.StatusNotFound, "file not found")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resumable.BuildFileResource(gmuxID, dn, mt, sz, sha, time.Unix(ct, 0).UTC(), time.Unix(exp, 0).UTC()))

	case http.MethodDelete:
		if !m.DeleteFileForToken(r.Context(), gmuxID, tokenID) {
			writeFileErr(w, http.StatusNotFound, "file not found")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))

	default:
		writeFileErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// ResolveForCandidate lazily streams a staged gmux_* file to the chosen upstream
// (AI Studio Project Files API or Vertex GCS Bucket) under a singleflight.Group
// lock so concurrent requests never upload the same file twice, and returns both
// the resolved upstream URI and the exact persisted MIMEType for Vertex backfill.
func (m *Manager) ResolveForCandidate(ctx context.Context, gmuxID string, cand scheduler.Candidate) (vertexnorm.FileResolution, error) {
	return m.ResolveForTokenCandidateWithModel(ctx, "", gmuxID, cand, "")
}

// ResolveForCandidateWithModel selects the region-matched Vertex GCS bucket
// (using gcs_buckets[us|eu|global] with gcs_bucket fallback) for upstreamModel.
func (m *Manager) ResolveForCandidateWithModel(ctx context.Context, gmuxID string, cand scheduler.Candidate, upstreamModel string) (vertexnorm.FileResolution, error) {
	return m.ResolveForTokenCandidateWithModel(ctx, "", gmuxID, cand, upstreamModel)
}

// ResolveForTokenCandidateWithModel enforces tenant token_id ownership when tokenID is
// non-empty before lazily streaming a staged gmux_* file to the chosen upstream candidate.
func (m *Manager) ResolveForTokenCandidateWithModel(ctx context.Context, tokenID, gmuxID string, cand scheduler.Candidate, upstreamModel string) (vertexnorm.FileResolution, error) {
	now := time.Now().UTC()

	var ownerToken, mimeType, localPath string
	var sizeBytes int64
	var localEvicted int
	err := m.db.QueryRow(
		`SELECT token_id, mime_type, local_path, size_bytes, local_evicted FROM file_entries WHERE gmux_id = ? AND expires_at > ?`,
		gmuxID, now.Unix(),
	).Scan(&ownerToken, &mimeType, &localPath, &sizeBytes, &localEvicted)
	if err != nil {
		return vertexnorm.FileResolution{}, fmt.Errorf("virtual file %q not found or expired", gmuxID)
	}
	if tokenID != "" && ownerToken != "" && ownerToken != tokenID {
		return vertexnorm.FileResolution{}, fmt.Errorf("virtual file %q not found or expired", gmuxID)
	}
	_, _ = m.db.Exec(`UPDATE file_entries SET last_accessed_at = ? WHERE gmux_id = ?`, now.Unix(), gmuxID)

	targetKey := cand.ProjectID
	var targetBucket string
	if cand.BackendFamily == "vertex" {
		if cand.VertexChannel == nil {
			return vertexnorm.FileResolution{}, fmt.Errorf("vertex channel %q unavailable for Files bridge", cand.ChannelID)
		}
		loc := vertexnorm.RegionForModel(upstreamModel, cand.VertexChannel.DefaultLocation)
		targetBucket = cand.VertexChannel.BucketForLocation(loc)
		if targetBucket == "" {
			return vertexnorm.FileResolution{}, fmt.Errorf("vertex channel %q has no gcs_bucket/gcs_buckets configured for location %q", cand.ChannelID, loc)
		}
		targetKey = "gcs:" + targetBucket
	} else {
		targetKey = "ais:" + cand.ProjectID
	}

	// Fast SQLite cache check for existing upstream upload.
	var cachedURI string
	err = m.db.QueryRow(
		`SELECT upstream_uri FROM file_upstream_maps WHERE gmux_id = ? AND target_key = ? AND expires_at > ?`,
		gmuxID, targetKey, now.Unix(),
	).Scan(&cachedURI)
	if err == nil && cachedURI != "" {
		return vertexnorm.FileResolution{URI: cachedURI, MIMEType: mimeType}, nil
	}

	if localEvicted != 0 {
		return vertexnorm.FileResolution{}, fmt.Errorf("local staged copy of %q was evicted and cannot be pushed to new target %s", gmuxID, targetKey)
	}

	// Singleflight deduplication prevents N concurrent requests from pushing a 500MB video N times!
	sfKey := gmuxID + "|" + targetKey
	val, err, _ := m.sfGroup.Do(sfKey, func() (any, error) {
		// Re-check DB inside singleflight.
		var recheck string
		if err := m.db.QueryRow(
			`SELECT upstream_uri FROM file_upstream_maps WHERE gmux_id = ? AND target_key = ? AND expires_at > ?`,
			gmuxID, targetKey, time.Now().UTC().Unix(),
		).Scan(&recheck); err == nil && recheck != "" {
			return vertexnorm.FileResolution{URI: recheck, MIMEType: mimeType}, nil
		}

		var uri, remoteRef string
		var upErr error
		if cand.BackendFamily == "vertex" {
			uri, remoteRef, upErr = m.pushToVertexGCS(ctx, cand.VertexChannel, targetBucket, gmuxID, localPath, mimeType, sizeBytes)
		} else {
			uri, remoteRef, upErr = m.pushToAIStudioFiles(ctx, cand.AIStudioChannel, cand.AIStudioKey, gmuxID, localPath, mimeType, sizeBytes)
		}
		if upErr != nil {
			return vertexnorm.FileResolution{}, upErr
		}

		exp := time.Now().UTC().Add(time.Duration(m.cfgMgr.Get().Files.RetentionHours) * time.Hour)
		_, _ = m.db.Exec(
			`INSERT OR REPLACE INTO file_upstream_maps (gmux_id, target_key, backend_family, channel_id, upstream_uri, remote_ref, size_bytes, created_at, expires_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			gmuxID, targetKey, cand.BackendFamily, cand.ChannelID, uri, remoteRef, sizeBytes, time.Now().UTC().Unix(), exp.Unix(),
		)
		return vertexnorm.FileResolution{URI: uri, MIMEType: mimeType}, nil
	})
	if err != nil {
		return vertexnorm.FileResolution{}, err
	}
	return val.(vertexnorm.FileResolution), nil
}

func (m *Manager) pushToAIStudioFiles(
	ctx context.Context,
	ch *config.AIStudioChannel,
	key *config.AIStudioKey,
	gmuxID, localPath, mimeType string,
	sizeBytes int64,
) (string, string, error) {
	client, err := m.proxyPool.ClientFor(ch.ProxyURL)
	if err != nil {
		return "", "", err
	}
	// Step 1: Initiate resumable upload against AI Studio /upload/v1beta/files
	startURL := aistudio.BuildURL(ch, "/upload/v1beta/files", "")
	metaBody, _ := json.Marshal(map[string]any{"file": map[string]any{"display_name": gmuxID}})
	startReq, err := http.NewRequestWithContext(ctx, http.MethodPost, startURL, bytes.NewReader(metaBody))
	if err != nil {
		return "", "", err
	}
	startReq.Header.Set("x-goog-api-key", key.APIKey)
	startReq.Header.Set("X-Goog-Upload-Protocol", "resumable")
	startReq.Header.Set("X-Goog-Upload-Command", "start")
	startReq.Header.Set("X-Goog-Upload-Header-Content-Length", strconv.FormatInt(sizeBytes, 10))
	startReq.Header.Set("X-Goog-Upload-Header-Content-Type", mimeType)
	startReq.Header.Set("Content-Type", "application/json")

	startResp, err := client.Do(startReq)
	if err != nil {
		return "", "", errors.New(proxy.SanitizeError(err))
	}
	startErrBody, _ := io.ReadAll(io.LimitReader(startResp.Body, 64<<10))
	_ = startResp.Body.Close()
	if startResp.StatusCode == http.StatusTooManyRequests || bytes.Contains(bytes.ToLower(startErrBody), []byte("quota")) {
		return "", "", fmt.Errorf("%w: %s", ErrProjectStorageFull, string(startErrBody))
	}
	if startResp.StatusCode >= 400 {
		return "", "", fmt.Errorf("aistudio files start HTTP %d: %s", startResp.StatusCode, string(startErrBody))
	}
	uploadURL := strings.TrimSpace(startResp.Header.Get("X-Goog-Upload-URL"))
	if uploadURL == "" {
		return "", "", fmt.Errorf("aistudio files start missing X-Goog-Upload-URL")
	}
	if err := validateUpstreamUploadURL(startURL, uploadURL); err != nil {
		return "", "", err
	}

	// Step 2: Stream file bytes via io.Pipe (constant < 8 MB memory footprint).
	f, err := os.Open(localPath)
	if err != nil {
		return "", "", err
	}
	defer f.Close()

	pr, pw := io.Pipe()
	go func() {
		buf := make([]byte, 256*1024)
		_, copyErr := io.CopyBuffer(pw, f, buf)
		_ = pw.CloseWithError(copyErr)
	}()

	upReq, err := http.NewRequestWithContext(ctx, http.MethodPut, uploadURL, pr)
	if err != nil {
		return "", "", err
	}
	upReq.ContentLength = sizeBytes
	upReq.Header.Set("X-Goog-Upload-Offset", "0")
	upReq.Header.Set("X-Goog-Upload-Command", "upload, finalize")
	upReq.Header.Set("Content-Type", mimeType)

	upResp, err := client.Do(upReq)
	if err != nil {
		return "", "", errors.New(proxy.SanitizeError(err))
	}
	respBody, _ := io.ReadAll(io.LimitReader(upResp.Body, 256<<10))
	_ = upResp.Body.Close()
	if upResp.StatusCode == http.StatusTooManyRequests {
		return "", "", fmt.Errorf("%w: %s", ErrProjectStorageFull, string(respBody))
	}
	if upResp.StatusCode >= 400 {
		return "", "", fmt.Errorf("aistudio files upload HTTP %d: %s", upResp.StatusCode, string(respBody))
	}

	var parsed struct {
		File struct {
			Name string `json:"name"`
			URI  string `json:"uri"`
		} `json:"file"`
	}
	if err := json.Unmarshal(respBody, &parsed); err != nil || parsed.File.URI == "" {
		return "", "", fmt.Errorf("parse aistudio upload response: %s", string(respBody))
	}
	return parsed.File.URI, parsed.File.Name, nil
}

func (m *Manager) pushToVertexGCS(
	ctx context.Context,
	ch *config.VertexChannel,
	bucket, gmuxID, localPath, mimeType string,
	sizeBytes int64,
) (string, string, error) {
	if strings.TrimSpace(bucket) == "" {
		bucket = ch.BucketForLocation(ch.DefaultLocation)
	}
	cfg := m.cfgMgr.Get().Files
	// Enforce gcs_max_active_bytes ceiling to prevent runaway GCS storage bills.
	var activeGCSBytes int64
	_ = m.db.QueryRow(
		`SELECT COALESCE(SUM(size_bytes), 0) FROM file_upstream_maps WHERE backend_family = 'vertex' AND expires_at > ?`,
		time.Now().UTC().Unix(),
	).Scan(&activeGCSBytes)
	if cfg.GCSMaxActiveBytes > 0 && activeGCSBytes+sizeBytes > cfg.GCSMaxActiveBytes {
		return "", "", fmt.Errorf("%w: vertex GCS active cap (%d bytes) reached", ErrStorageQuotaExceeded, cfg.GCSMaxActiveBytes)
	}

	token, err := m.vtxTrans.AccessToken(ctx, ch)
	if err != nil {
		return "", "", fmt.Errorf("vertex gcs oauth2: %w", err)
	}
	client, err := m.vtxTrans.HTTPClient(ch)
	if err != nil {
		return "", "", err
	}

	objectName := cfg.GCSPrefix + gmuxID
	uploadURL := fmt.Sprintf("https://storage.googleapis.com/upload/storage/v1/b/%s/o?uploadType=media&name=%s",
		url.PathEscape(bucket), url.QueryEscape(objectName))

	f, err := os.Open(localPath)
	if err != nil {
		return "", "", err
	}
	defer f.Close()

	pr, pw := io.Pipe()
	go func() {
		buf := make([]byte, 256*1024)
		_, copyErr := io.CopyBuffer(pw, f, buf)
		_ = pw.CloseWithError(copyErr)
	}()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, uploadURL, pr)
	if err != nil {
		return "", "", err
	}
	req.ContentLength = sizeBytes
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", mimeType)

	resp, err := client.Do(req)
	if err != nil {
		return "", "", errors.New(proxy.SanitizeError(err))
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	_ = resp.Body.Close()
	if resp.StatusCode >= 400 {
		return "", "", fmt.Errorf("vertex gcs upload HTTP %d: %s", resp.StatusCode, string(body))
	}

	gsURI := fmt.Sprintf("gs://%s/%s", bucket, objectName)
	return gsURI, bucket + "/" + objectName, nil
}

// ensureLocalCapacity checks local disk usage and LRU-evicts local copies of files
// that have ALREADY been pushed upstream when usage exceeds 85% or MaxLocalBytes.
func (m *Manager) ensureLocalCapacity(cfg config.FilesConfig, incomingBytes int64) error {
	if cfg.MaxLocalBytes <= 0 {
		return nil
	}
	var currentBytes int64
	_ = m.db.QueryRow(`SELECT COALESCE(SUM(size_bytes), 0) FROM file_entries WHERE local_evicted = 0`).Scan(&currentBytes)
	currentBytes += m.inFlightBytes.Load()

	highWatermark := int64(float64(cfg.MaxLocalBytes) * 0.85)
	if currentBytes+incomingBytes <= highWatermark {
		return nil
	}

	// Evict LRU local physical files that already exist in at least one cloud upstream.
	// Collect rows and close the cursor BEFORE running UPDATE so SQLite's single-connection
	// pool (SetMaxOpenConns(1)) never deadlocks on a nested write.
	type evictCandidate struct {
		id   string
		path string
		size int64
	}
	var candidates []evictCandidate
	rows, err := m.db.Query(
		`SELECT fe.gmux_id, fe.local_path, fe.size_bytes
		 FROM file_entries fe
		 WHERE fe.local_evicted = 0
		   AND EXISTS (SELECT 1 FROM file_upstream_maps fum WHERE fum.gmux_id = fe.gmux_id AND fum.expires_at > ?)
		 ORDER BY fe.last_accessed_at ASC`,
		time.Now().UTC().Unix(),
	)
	if err == nil {
		for rows.Next() {
			var c evictCandidate
			if rows.Scan(&c.id, &c.path, &c.size) == nil {
				candidates = append(candidates, c)
			}
		}
		_ = rows.Close()
	}
	for _, c := range candidates {
		if currentBytes+incomingBytes <= highWatermark {
			break
		}
		_ = os.Remove(c.path)
		_, _ = m.db.Exec(`UPDATE file_entries SET local_evicted = 1 WHERE gmux_id = ?`, c.id)
		currentBytes -= c.size
	}

	if currentBytes+incomingBytes > cfg.MaxLocalBytes {
		return fmt.Errorf("%w: local staging dir full (%d / %d bytes)", ErrStorageQuotaExceeded, currentBytes+incomingBytes, cfg.MaxLocalBytes)
	}
	return nil
}

// validateUpstreamUploadURL ensures the X-Goog-Upload-URL returned by an AI Studio
// upstream stays on the same scheme/host (or *.googleapis.com for official endpoints).
func validateUpstreamUploadURL(startURL, uploadURL string) error {
	su, err := url.Parse(startURL)
	if err != nil {
		return fmt.Errorf("invalid start URL: %w", err)
	}
	uu, err := url.Parse(uploadURL)
	if err != nil || (uu.Scheme != "http" && uu.Scheme != "https") || uu.Hostname() == "" {
		return errors.New("aistudio files start returned invalid X-Goog-Upload-URL")
	}
	if uu.User != nil {
		return errors.New("aistudio files start returned X-Goog-Upload-URL with embedded credentials")
	}
	startHost := strings.ToLower(su.Hostname())
	upHost := strings.ToLower(uu.Hostname())
	if upHost == startHost && strings.EqualFold(uu.Scheme, su.Scheme) {
		return nil
	}
	if strings.EqualFold(uu.Scheme, "https") &&
		(startHost == "googleapis.com" || strings.HasSuffix(startHost, ".googleapis.com")) &&
		(upHost == "googleapis.com" || strings.HasSuffix(upHost, ".googleapis.com")) {
		return nil
	}
	return fmt.Errorf("aistudio files start returned untrusted upload host %q", uu.Host)
}

// DeleteFileForToken deletes a virtual file only when owned by tokenID.
func (m *Manager) DeleteFileForToken(ctx context.Context, gmuxID, tokenID string) bool {
	var owner string
	if err := m.db.QueryRow(`SELECT token_id FROM file_entries WHERE gmux_id = ?`, gmuxID).Scan(&owner); err != nil {
		return false
	}
	if tokenID != "" && owner != "" && owner != tokenID {
		return false
	}
	m.DeleteFile(ctx, gmuxID)
	return true
}

// DeleteFile deletes a virtual file locally and triggers best-effort remote deletion on GCS/AI Studio.
func (m *Manager) DeleteFile(ctx context.Context, gmuxID string) {
	var localPath string
	if err := m.db.QueryRow(`SELECT local_path FROM file_entries WHERE gmux_id = ?`, gmuxID).Scan(&localPath); err == nil && localPath != "" {
		_ = os.Remove(localPath)
	}
	rows, err := m.db.Query(`SELECT backend_family, channel_id, remote_ref FROM file_upstream_maps WHERE gmux_id = ?`, gmuxID)
	if err == nil {
		type remoteTarget struct{ family, chID, ref string }
		var remotes []remoteTarget
		for rows.Next() {
			var rt remoteTarget
			if rows.Scan(&rt.family, &rt.chID, &rt.ref) == nil {
				remotes = append(remotes, rt)
			}
		}
		_ = rows.Close()
		for _, rt := range remotes {
			go m.deleteRemoteObject(context.Background(), rt.family, rt.chID, rt.ref)
		}
	}
	_, _ = m.db.Exec(`DELETE FROM file_upstream_maps WHERE gmux_id = ?`, gmuxID)
	_, _ = m.db.Exec(`DELETE FROM file_entries WHERE gmux_id = ?`, gmuxID)
}

func (m *Manager) deleteRemoteObject(ctx context.Context, family, channelID, remoteRef string) {
	if remoteRef == "" {
		return
	}
	cfg := m.cfgMgr.Get()
	if family == "vertex" {
		slash := strings.IndexByte(remoteRef, '/')
		if slash <= 0 {
			return
		}
		bucket, obj := remoteRef[:slash], remoteRef[slash+1:]
		for i := range cfg.Upstreams.Vertex {
			ch := &cfg.Upstreams.Vertex[i]
			if ch.ID != channelID {
				continue
			}
			tok, err := m.vtxTrans.AccessToken(ctx, ch)
			if err != nil {
				return
			}
			client, err := m.vtxTrans.HTTPClient(ch)
			if err != nil {
				return
			}
			delURL := fmt.Sprintf("https://storage.googleapis.com/storage/v1/b/%s/o/%s",
				url.PathEscape(bucket), url.PathEscape(obj))
			req, _ := http.NewRequestWithContext(ctx, http.MethodDelete, delURL, nil)
			req.Header.Set("Authorization", "Bearer "+tok)
			if resp, err := client.Do(req); err == nil && resp != nil {
				_ = resp.Body.Close()
			}
			return
		}
	}
}

// ProbeGCSLifecycle checks each enabled Vertex channel's GCS buckets (both legacy
// gcs_bucket and multi-region gcs_buckets) at startup for a 2-day Lifecycle Delete rule
// covering gemmux-tmp/, storing non-blocking warnings with ready-to-run gcloud commands
// if missing or lacking storage.admin permission.
func (m *Manager) ProbeGCSLifecycle(ctx context.Context) {
	cfg := m.cfgMgr.Get()
	prefix := cfg.Files.GCSPrefix
	var warnings []GCSLifecycleWarning

	for i := range cfg.Upstreams.Vertex {
		ch := &cfg.Upstreams.Vertex[i]
		if !ch.Enabled {
			continue
		}
		bucketSet := make(map[string]struct{})
		if b := strings.TrimSpace(ch.GCSBucket); b != "" {
			bucketSet[b] = struct{}{}
		}
		for _, b := range ch.GCSBuckets {
			if b = strings.TrimSpace(b); b != "" {
				bucketSet[b] = struct{}{}
			}
		}
		if len(bucketSet) == 0 {
			continue
		}
		buckets := make([]string, 0, len(bucketSet))
		for b := range bucketSet {
			buckets = append(buckets, b)
		}
		sort.Strings(buckets)

		tok, tokErr := m.vtxTrans.AccessToken(ctx, ch)
		client, cliErr := m.vtxTrans.HTTPClient(ch)
		for _, bucket := range buckets {
			gcloudCmd := fmt.Sprintf(
				`gcloud storage buckets update gs://%s --lifecycle-file=<(echo '{"rule":[{"action":{"type":"Delete"},"condition":{"age":2,"matchesPrefix":["%s"]}}]}')`,
				bucket, prefix,
			)
			if tokErr != nil {
				warnings = append(warnings, GCSLifecycleWarning{
					ChannelID: ch.ID, Bucket: bucket,
					Message: "Could not authenticate to inspect GCS bucket lifecycle; GemMux active 48h GC remains enabled.",
					Command: gcloudCmd,
				})
				continue
			}
			if cliErr != nil {
				continue
			}
			probeURL := fmt.Sprintf("https://storage.googleapis.com/storage/v1/b/%s?fields=lifecycle", url.PathEscape(bucket))
			req, _ := http.NewRequestWithContext(ctx, http.MethodGet, probeURL, nil)
			req.Header.Set("Authorization", "Bearer "+tok)
			resp, err := client.Do(req)
			if err != nil {
				continue
			}
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 128<<10))
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK || !bytes.Contains(body, []byte(prefix)) {
				warnings = append(warnings, GCSLifecycleWarning{
					ChannelID: ch.ID,
					Bucket:    bucket,
					Message:   fmt.Sprintf("GCS bucket %q lacks a verified 2-day Lifecycle Delete rule on prefix %q (active GemMux GC will still clean expired objects).", bucket, prefix),
					Command:   gcloudCmd,
				})
			}
		}
	}

	m.warnMu.Lock()
	m.lifecycleWarnings = warnings
	m.warnMu.Unlock()
}

// SnapshotStatus returns active staged files, total bytes, and GCS lifecycle warnings for the WebUI.
func (m *Manager) SnapshotStatus() map[string]any {
	now := time.Now().UTC().Unix()
	var localBytes, gcsBytes int64
	_ = m.db.QueryRow(`SELECT COALESCE(SUM(size_bytes), 0) FROM file_entries WHERE local_evicted = 0 AND expires_at > ?`, now).Scan(&localBytes)
	_ = m.db.QueryRow(`SELECT COALESCE(SUM(size_bytes), 0) FROM file_upstream_maps WHERE backend_family = 'vertex' AND expires_at > ?`, now).Scan(&gcsBytes)

	rows, err := m.db.Query(
		`SELECT fe.gmux_id, fe.token_id, fe.display_name, fe.mime_type, fe.size_bytes, fe.sha256_hex, fe.local_evicted, fe.created_at, fe.expires_at,
		        (SELECT COUNT(*) FROM file_upstream_maps fum WHERE fum.gmux_id = fe.gmux_id AND fum.expires_at > ?)
		 FROM file_entries fe WHERE fe.expires_at > ? ORDER BY fe.created_at DESC LIMIT 100`,
		now, now,
	)
	entries := make([]FileEntry, 0)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var e FileEntry
			var ev int
			var ct, exp int64
			if rows.Scan(&e.GmuxID, &e.TokenID, &e.DisplayName, &e.MIMEType, &e.SizeBytes, &e.SHA256Hex, &ev, &ct, &exp, &e.UpstreamCount) == nil {
				e.LocalEvicted = ev != 0
				e.CreatedAt = time.Unix(ct, 0).UTC()
				e.ExpiresAt = time.Unix(exp, 0).UTC()
				entries = append(entries, e)
			}
		}
	}

	m.warnMu.RLock()
	warns := append([]GCSLifecycleWarning{}, m.lifecycleWarnings...)
	m.warnMu.RUnlock()

	cfg := m.cfgMgr.Get().Files
	return map[string]any{
		"local_bytes":        localBytes,
		"max_local_bytes":    cfg.MaxLocalBytes,
		"gcs_active_bytes":   gcsBytes,
		"gcs_max_bytes":      cfg.GCSMaxActiveBytes,
		"entries":            entries,
		"lifecycle_warnings": warns,
	}
}

func (m *Manager) reaperLoop() {
	defer m.wg.Done()
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()

	for {
		select {
		case <-m.stopCh:
			return
		case <-ticker.C:
			m.reapAbandonedSessions()
			m.reapExpiredFiles()
		}
	}
}

func (m *Manager) reapAbandonedSessions() {
	idleMax := time.Duration(m.cfgMgr.Get().Files.UploadIdleMin) * time.Minute
	cutoff := time.Now().UTC().Add(-idleMax)

	m.sessMu.Lock()
	var stale []*uploadSession
	for _, s := range m.sessions {
		stale = append(stale, s)
	}
	m.sessMu.Unlock()

	for _, s := range stale {
		s.mu.Lock()
		if s.lastActive.Before(cutoff) {
			m.destroySessionLocked(s)
		}
		s.mu.Unlock()
	}
}

func (m *Manager) reapExpiredFiles() {
	now := time.Now().UTC().Unix()
	rows, err := m.db.Query(`SELECT gmux_id FROM file_entries WHERE expires_at <= ?`, now)
	if err != nil {
		return
	}
	var ids []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	_ = rows.Close()
	for _, id := range ids {
		m.DeleteFile(context.Background(), id)
	}
}

func writeFileErr(w http.ResponseWriter, status int, msg string) {
	ct, b := vertexnorm.NormalizeErrorEnvelope(vertexnorm.ProtocolGemini, status, []byte(msg))
	w.Header().Set("Content-Type", ct)
	w.WriteHeader(status)
	_, _ = w.Write(b)
}
