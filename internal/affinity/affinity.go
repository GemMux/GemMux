// Package affinity maintains GemMux's unified sticky routing table for ALL
// project-scoped stateful Google resources (interactions, cachedContents,
// batches, voices, agents, environments, fileSearchStores).
//
// Hot reads are served 100% from an in-memory bounded LRU (< 100 ns, zero DB read).
// Writes batch asynchronously into SQLite WAL, while background=true tasks
// persist synchronously before returning 200 OK so restarts never strand jobs.
package affinity

import (
	"container/list"
	"database/sql"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// PaidTierRetention aligns with Google Paid Tier Interactions 55-day retention.
	PaidTierRetention = 55 * 24 * time.Hour
	// FreeTierRetention aligns with Free Tier 24-hour retention.
	FreeTierRetention = 24 * time.Hour
)

// Record pins a stateful resource ID (or OpenAI synthetic response ID) to its upstream owner.
type Record struct {
	ResourceID    string    `json:"resource_id"`
	ResourceKind  string    `json:"resource_kind"`  // interaction | cached_content | batch | voice | agent | environment | file_search_store
	UpstreamID    string    `json:"upstream_id"`    // Usually same as ResourceID; differs for synthetic resp_local_*
	TokenID       string    `json:"token_id,omitempty"`
	BackendFamily string    `json:"backend_family"` // aistudio | vertex
	ChannelID     string    `json:"channel_id"`
	ProjectID     string    `json:"project_id"`
	KeyID         string    `json:"key_id"`
	Location      string    `json:"location,omitempty"`
	IsBackground  bool      `json:"is_background"`
	ExpiresAt     time.Time `json:"expires_at"`
}

// Store implements the memory-LRU + async/sync SQL (SQLite WAL or PostgreSQL) affinity engine.
type Store struct {
	db      *sql.DB
	dialect string // sqlite | postgres
	maxSize int

	mu    sync.RWMutex
	items map[string]*list.Element
	lru   *list.List

	writeCh chan Record
	stopCh  chan struct{}
	wg      sync.WaitGroup
}

type lruEntry struct {
	key string
	rec Record
}

// New initializes the resource_affinity table in SQLite WAL, preloads unexpired
// records into memory, and starts the async batch writer goroutine.
func New(db *sql.DB, maxEntries int) (*Store, error) {
	return NewWithDialect(db, "sqlite", maxEntries)
}

// NewWithDialect initializes the resource_affinity store for either "sqlite" or "postgres".
func NewWithDialect(db *sql.DB, dialect string, maxEntries int) (*Store, error) {
	if maxEntries <= 0 {
		maxEntries = 65536
	}
	if dialect == "" {
		dialect = "sqlite"
	}
	s := &Store{
		db:      db,
		dialect: dialect,
		maxSize: maxEntries,
		items:   make(map[string]*list.Element, 1024),
		lru:     list.New(),
		writeCh: make(chan Record, 2048),
		stopCh:  make(chan struct{}),
	}
	if db != nil {
		if err := s.migrate(); err != nil {
			return nil, err
		}
		if err := s.preload(); err != nil {
			return nil, err
		}
		s.wg.Add(1)
		go s.batchWriter()
	}
	return s, nil
}

func (s *Store) q(query string) string {
	if s.dialect != "postgres" {
		return query
	}
	var b strings.Builder
	b.Grow(len(query) + 16)
	idx := 1
	for i := 0; i < len(query); i++ {
		if query[i] == '?' {
			b.WriteByte('$')
			b.WriteString(strconv.Itoa(idx))
			idx++
		} else {
			b.WriteByte(query[i])
		}
	}
	return b.String()
}

func (s *Store) migrate() error {
	intCol := "INTEGER"
	if s.dialect == "postgres" {
		intCol = "BIGINT"
	}
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS resource_affinity (
	resource_id TEXT PRIMARY KEY,
	resource_kind TEXT NOT NULL,
	upstream_id TEXT NOT NULL,
	token_id TEXT NOT NULL DEFAULT '',
	backend_family TEXT NOT NULL,
	channel_id TEXT NOT NULL,
	project_id TEXT NOT NULL,
	key_id TEXT NOT NULL,
	location TEXT NOT NULL DEFAULT '',
	is_background INTEGER NOT NULL DEFAULT 0,
	expires_at ` + intCol + ` NOT NULL
)`,
		`CREATE INDEX IF NOT EXISTS idx_resource_affinity_exp ON resource_affinity(expires_at)`,
	}
	for _, stmt := range stmts {
		if _, err := s.db.Exec(stmt); err != nil {
			return err
		}
	}
	// Idempotent schema upgrade for pre-v0.4.1 databases lacking token_id.
	_, _ = s.db.Exec(`ALTER TABLE resource_affinity ADD COLUMN token_id TEXT NOT NULL DEFAULT ''`)
	return nil
}

func (s *Store) preload() error {
	now := time.Now().UTC().Unix()
	_, _ = s.db.Exec(s.q(`DELETE FROM resource_affinity WHERE expires_at < ?`), now)

	rows, err := s.db.Query(
		s.q(`SELECT resource_id, resource_kind, upstream_id, token_id, backend_family, channel_id, project_id, key_id, location, is_background, expires_at
		 FROM resource_affinity WHERE expires_at >= ? ORDER BY expires_at DESC LIMIT ?`),
		now, s.maxSize,
	)
	if err != nil {
		return err
	}
	defer rows.Close()

	for rows.Next() {
		var r Record
		var bg int
		var exp int64
		if err := rows.Scan(
			&r.ResourceID, &r.ResourceKind, &r.UpstreamID, &r.TokenID, &r.BackendFamily,
			&r.ChannelID, &r.ProjectID, &r.KeyID, &r.Location, &bg, &exp,
		); err != nil {
			return err
		}
		r.IsBackground = bg != 0
		r.ExpiresAt = time.Unix(exp, 0).UTC()
		s.putMemory(r)
	}
	return nil
}

// Get reads exclusively from the in-memory LRU (< 100 ns, zero SQLite I/O).
func (s *Store) Get(resourceID string) (Record, bool) {
	id := normalizeResourceKey(resourceID)
	if id == "" {
		return Record{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	elem, ok := s.items[id]
	if !ok {
		return Record{}, false
	}
	ent := elem.Value.(*lruEntry)
	if !ent.rec.ExpiresAt.IsZero() && time.Now().UTC().After(ent.rec.ExpiresAt) {
		s.lru.Remove(elem)
		delete(s.items, id)
		return Record{}, false
	}
	s.lru.MoveToFront(elem)
	return ent.rec, true
}

// Put writes to the in-memory LRU immediately and enqueues an async SQLite WAL write.
func (s *Store) Put(rec Record) {
	rec = normalizeRecord(rec)
	if rec.ResourceID == "" {
		return
	}
	s.putMemory(rec)
	if s.db == nil {
		return
	}
	select {
	case s.writeCh <- rec:
	default:
		// Channel saturated under extreme load; persist asynchronously without blocking request.
		go s.persistBatch([]Record{rec})
	}
}

// PutSync writes to both memory LRU and SQLite WAL synchronously before returning.
// Used for background=true long tasks (e.g. Deep Research) so crashes never lose state.
func (s *Store) PutSync(rec Record) error {
	rec = normalizeRecord(rec)
	if rec.ResourceID == "" {
		return nil
	}
	s.putMemory(rec)
	if s.db == nil {
		return nil
	}
	return s.persistOne(rec)
}

// Delete removes a resource affinity record from memory and SQLite.
func (s *Store) Delete(resourceID string) {
	id := normalizeResourceKey(resourceID)
	if id == "" {
		return
	}
	s.mu.Lock()
	if elem, ok := s.items[id]; ok {
		s.lru.Remove(elem)
		delete(s.items, id)
	}
	s.mu.Unlock()
	if s.db != nil {
		go func() {
			_, _ = s.db.Exec(s.q(`DELETE FROM resource_affinity WHERE resource_id = ?`), id)
		}()
	}
}

// Close flushes pending async writes into SQLite WAL cleanly before shutdown.
func (s *Store) Close() {
	if s == nil || s.db == nil {
		return
	}
	select {
	case <-s.stopCh:
	default:
		close(s.stopCh)
	}
	s.wg.Wait()
}

func normalizeResourceKey(id string) string {
	return strings.TrimSpace(id)
}

func normalizeRecord(r Record) Record {
	r.ResourceID = normalizeResourceKey(r.ResourceID)
	if strings.TrimSpace(r.UpstreamID) == "" {
		r.UpstreamID = r.ResourceID
	}
	if r.ExpiresAt.IsZero() {
		r.ExpiresAt = time.Now().UTC().Add(PaidTierRetention)
	}
	return r
}

func (s *Store) putMemory(rec Record) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if elem, ok := s.items[rec.ResourceID]; ok {
		elem.Value.(*lruEntry).rec = rec
		s.lru.MoveToFront(elem)
		return
	}
	elem := s.lru.PushFront(&lruEntry{key: rec.ResourceID, rec: rec})
	s.items[rec.ResourceID] = elem
	for s.lru.Len() > s.maxSize {
		oldest := s.lru.Back()
		if oldest == nil {
			break
		}
		ent := oldest.Value.(*lruEntry)
		delete(s.items, ent.key)
		s.lru.Remove(oldest)
	}
}

func (s *Store) batchWriter() {
	defer s.wg.Done()
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()

	buf := make([]Record, 0, 64)
	flush := func() {
		if len(buf) == 0 {
			return
		}
		s.persistBatch(buf)
		buf = buf[:0]
	}

	for {
		select {
		case rec := <-s.writeCh:
			buf = append(buf, rec)
			if len(buf) >= 64 {
				flush()
			}
		case <-ticker.C:
			flush()
		case <-s.stopCh:
			// Drain remaining items before exit.
			for {
				select {
				case rec := <-s.writeCh:
					buf = append(buf, rec)
				default:
					flush()
					return
				}
			}
		}
	}
}

func (s *Store) persistOne(r Record) error {
	bg := 0
	if r.IsBackground {
		bg = 1
	}
	_, err := s.db.Exec(
		s.q(`INSERT INTO resource_affinity (resource_id, resource_kind, upstream_id, token_id, backend_family, channel_id, project_id, key_id, location, is_background, expires_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(resource_id) DO UPDATE SET
		   upstream_id=excluded.upstream_id,
		   token_id=excluded.token_id,
		   backend_family=excluded.backend_family,
		   channel_id=excluded.channel_id,
		   project_id=excluded.project_id,
		   key_id=excluded.key_id,
		   location=excluded.location,
		   is_background=excluded.is_background,
		   expires_at=excluded.expires_at`),
		r.ResourceID, r.ResourceKind, r.UpstreamID, r.TokenID, r.BackendFamily,
		r.ChannelID, r.ProjectID, r.KeyID, r.Location, bg, r.ExpiresAt.Unix(),
	)
	return err
}

func (s *Store) persistBatch(batch []Record) {
	tx, err := s.db.Begin()
	if err != nil {
		return
	}
	stmt, err := tx.Prepare(
		s.q(`INSERT INTO resource_affinity (resource_id, resource_kind, upstream_id, token_id, backend_family, channel_id, project_id, key_id, location, is_background, expires_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(resource_id) DO UPDATE SET
		   upstream_id=excluded.upstream_id,
		   token_id=excluded.token_id,
		   backend_family=excluded.backend_family,
		   channel_id=excluded.channel_id,
		   project_id=excluded.project_id,
		   key_id=excluded.key_id,
		   location=excluded.location,
		   is_background=excluded.is_background,
		   expires_at=excluded.expires_at`),
	)
	if err != nil {
		_ = tx.Rollback()
		return
	}
	defer stmt.Close()
	for _, r := range batch {
		bg := 0
		if r.IsBackground {
			bg = 1
		}
		_, _ = stmt.Exec(
			r.ResourceID, r.ResourceKind, r.UpstreamID, r.TokenID, r.BackendFamily,
			r.ChannelID, r.ProjectID, r.KeyID, r.Location, bg, r.ExpiresAt.Unix(),
		)
	}
	_ = tx.Commit()
}

// ParseStatefulResourcePath extracts (kind, id) from Google AI Studio / Interactions
// stateful resource sub-routes (both /v1/ and /v1beta/ prefixes).
// Examples:
//   - GET /v1beta/interactions/v1_abc          -> ("interaction", "v1_abc", true)
//   - POST /v1beta/interactions/v1_abc/cancel  -> ("interaction", "v1_abc", true)
//   - POST /v1beta/interactions/v1_abc:cancel  -> ("interaction", "v1_abc", true)
//   - GET /v1beta/cachedContents/cc_123        -> ("cached_content", "cc_123", true)
//   - GET /v1beta/batches/b_123                -> ("batch", "b_123", true)
//   - GET /v1beta/voices/voice_123             -> ("voice", "voice_123", true)
//   - GET /v1beta/agents/ag_123                -> ("agent", "ag_123", true)
//   - GET /v1beta/environments/env_123/files   -> ("environment", "env_123", true)
func ParseStatefulResourcePath(path string) (kind string, id string, ok bool) {
	rest := path
	switch {
	case strings.HasPrefix(path, "/v1beta/"):
		rest = strings.TrimPrefix(path, "/v1beta/")
	case strings.HasPrefix(path, "/v1/"):
		rest = strings.TrimPrefix(path, "/v1/")
	default:
		return "", "", false
	}

	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) < 2 {
		return "", "", false
	}

	collection := parts[0]
	rawID := parts[1]

	// Ignore special non-ID sub-paths like /v1beta/interactions/live or /v1beta/agents/templates.
	if collection == "interactions" && rawID == "live" {
		return "", "", false
	}
	if collection == "agents" && rawID == "templates" {
		if len(parts) < 3 {
			return "", "", false
		}
		rawID = parts[2]
	}

	// Strip trailing colon action (e.g. "v1_abc:cancel" or "v1_abc:webrtc").
	if colonIdx := strings.IndexByte(rawID, ':'); colonIdx > 0 {
		rawID = rawID[:colonIdx]
	}
	if rawID == "" {
		return "", "", false
	}

	switch collection {
	case "interactions":
		return "interaction", rawID, true
	case "cachedContents":
		return "cached_content", rawID, true
	case "batches":
		return "batch", rawID, true
	case "voices":
		return "voice", rawID, true
	case "agents":
		return "agent", rawID, true
	case "environments":
		return "environment", rawID, true
	case "fileSearchStores":
		return "file_search_store", rawID, true
	case "operations":
		return "operation", rawID, true
	case "webhooks":
		return "webhook", rawID, true
	default:
		return "", "", false
	}
}
