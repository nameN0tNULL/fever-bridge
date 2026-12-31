package database

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/nameN0tNULL/fever-bridge/internal/config"
	"github.com/nameN0tNULL/fever-bridge/internal/feed"
)

const (
	itemRetentionDays      = 14
	maxItemsPerSource      = 120
	readStateRetentionDays = 90
	maxStoredError         = 1000
)

type Store struct {
	db *sql.DB
}

type SourceState struct {
	SourceID      string     `json:"source_id"`
	State         string     `json:"state"`
	SiteURL       string     `json:"site_url"`
	LastStartedAt *time.Time `json:"last_started_at,omitempty"`
	LastSuccessAt *time.Time `json:"last_success_at,omitempty"`
	LastFailureAt *time.Time `json:"last_failure_at,omitempty"`
	RetryAt       *time.Time `json:"retry_at,omitempty"`
	ReadyUntil    *time.Time `json:"ready_until,omitempty"`
	LastError     string     `json:"last_error"`
	ItemCount     int        `json:"item_count"`
}

// ProcessedSnapshot deliberately contains no article body. PostgreSQL stores
// only durable status/metadata; Render memory owns full-text and translations.
type ProcessedSnapshot struct {
	State         string
	Parsed        feed.Parsed
	HasReady      bool
	ReadyUntil    time.Time
	RetryAt       time.Time
	LastStartedAt time.Time
	LastError     string
}

func Open(ctx context.Context, dsn string) (*Store, error) {
	dsn = strings.TrimSpace(dsn)
	if dsn == "" {
		return nil, nil
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, fmt.Errorf("open PostgreSQL: %w", err)
	}
	// Keep the pool deliberately small for a free PostgreSQL service.
	db.SetMaxOpenConns(4)
	db.SetMaxIdleConns(2)
	db.SetConnMaxIdleTime(5 * time.Minute)
	db.SetConnMaxLifetime(30 * time.Minute)
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("ping PostgreSQL: %w", err)
	}
	s := &Store{db: db}
	if err := s.migrate(ctx); err != nil {
		db.Close()
		return nil, err
	}
	if err := s.RecoverInterrupted(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

func (s *Store) Enabled() bool { return s != nil && s.db != nil }

// Ping checks connectivity without exposing or querying database statistics.
func (s *Store) Ping(ctx context.Context) error {
	if !s.Enabled() { return fmt.Errorf("PostgreSQL persistence is not configured") }
	return s.db.PingContext(ctx)
}

func (s *Store) migrate(ctx context.Context) error {
	statements := []string{
		`CREATE TABLE IF NOT EXISTS feverbridge_credentials (
			id SMALLINT PRIMARY KEY CHECK (id=1),
			admin_username VARCHAR(64) NOT NULL,
			admin_hash TEXT NOT NULL,
			fever_username VARCHAR(64) NOT NULL,
			fever_hash CHAR(64) NOT NULL,
			rss_hash CHAR(64) NOT NULL,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS sources (
			id VARCHAR(64) PRIMARY KEY,
			title VARCHAR(512) NOT NULL,
			url VARCHAR(2048) NOT NULL,
			group_name VARCHAR(128) NOT NULL DEFAULT 'Subscriptions',
			full_text BOOLEAN NOT NULL DEFAULT TRUE,
			fulltext_plugin VARCHAR(128) NOT NULL DEFAULT '',
			selector VARCHAR(512) NOT NULL DEFAULT '',
			plugin VARCHAR(128) NOT NULL DEFAULT '',
			bilingual BOOLEAN NOT NULL DEFAULT FALSE,
			enabled BOOLEAN NOT NULL DEFAULT TRUE,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS source_refresh (
			source_id VARCHAR(64) NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
			config_key VARCHAR(128) NOT NULL,
			payload JSONB NOT NULL,
			ready_count INTEGER NOT NULL DEFAULT 0,
			pending_count INTEGER NOT NULL DEFAULT 0,
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			PRIMARY KEY(source_id,config_key)
		)`,
		`CREATE TABLE IF NOT EXISTS translation_chunks (
			cache_key VARCHAR(64) PRIMARY KEY,
			translated TEXT NOT NULL,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE INDEX IF NOT EXISTS translation_chunks_created_idx ON translation_chunks(created_at)`,
		`CREATE TABLE IF NOT EXISTS source_state (
			source_id VARCHAR(64) PRIMARY KEY REFERENCES sources(id) ON DELETE CASCADE,
			state VARCHAR(16) NOT NULL DEFAULT 'idle' CHECK (state IN ('idle','processing','ready','failed')),
			site_url VARCHAR(2048) NOT NULL DEFAULT '',
			last_started_at TIMESTAMPTZ,
			last_success_at TIMESTAMPTZ,
			last_failure_at TIMESTAMPTZ,
			retry_at TIMESTAMPTZ,
			ready_until TIMESTAMPTZ,
			last_error VARCHAR(1000) NOT NULL DEFAULT '',
			item_count INTEGER NOT NULL DEFAULT 0,
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS feed_items (
			source_id VARCHAR(64) NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
			item_id BIGINT NOT NULL,
			feed_id BIGINT NOT NULL,
			url VARCHAR(2048) NOT NULL DEFAULT '',
			title VARCHAR(512) NOT NULL DEFAULT '',
			published_at TIMESTAMPTZ NOT NULL,
			content_hash CHAR(64) NOT NULL DEFAULT '',
			content_bytes INTEGER NOT NULL DEFAULT 0,
			fulltext_state VARCHAR(16) NOT NULL DEFAULT 'skipped' CHECK (fulltext_state IN ('pending','ready','skipped','failed')),
			translation_state VARCHAR(16) NOT NULL DEFAULT 'skipped' CHECK (translation_state IN ('pending','ready','skipped','failed')),
			first_seen_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			last_seen_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			PRIMARY KEY (source_id, item_id)
		)`,
		`CREATE TABLE IF NOT EXISTS item_state (
			source_id VARCHAR(64) NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
			item_id BIGINT NOT NULL,
			is_read BOOLEAN NOT NULL DEFAULT FALSE,
			is_saved BOOLEAN NOT NULL DEFAULT FALSE,
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			PRIMARY KEY (source_id, item_id)
		)`,
		// Compatibility cleanup for the brief pre-production schema. Full article
		// bodies, GUID strings and authors are intentionally not retained.
		`ALTER TABLE feed_items DROP COLUMN IF EXISTS content_html`,
		`ALTER TABLE feed_items DROP COLUMN IF EXISTS guid`,
		`ALTER TABLE feed_items DROP COLUMN IF EXISTS author`,
		`ALTER TABLE sources ADD COLUMN IF NOT EXISTS fulltext_plugin VARCHAR(128) NOT NULL DEFAULT ''`,
		`ALTER TABLE feed_items ADD COLUMN IF NOT EXISTS content_hash CHAR(64) NOT NULL DEFAULT ''`,
		`ALTER TABLE feed_items ADD COLUMN IF NOT EXISTS last_seen_at TIMESTAMPTZ NOT NULL DEFAULT NOW()`,
		`CREATE INDEX IF NOT EXISTS feed_items_source_published_idx ON feed_items(source_id, published_at DESC, item_id DESC)`,
		`CREATE INDEX IF NOT EXISTS feed_items_item_id_idx ON feed_items(item_id)`,
		`CREATE INDEX IF NOT EXISTS source_state_state_idx ON source_state(state, retry_at)`,
		`CREATE INDEX IF NOT EXISTS item_state_saved_idx ON item_state(is_saved, updated_at DESC) WHERE is_saved=TRUE`,
	}
	for _, stmt := range statements {
		if _, err := s.db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("database migration: %w", err)
		}
	}
	return nil
}

func (s *Store) RecoverInterrupted(ctx context.Context) error {
	if !s.Enabled() {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `
		UPDATE source_state
		SET state='failed', retry_at=NOW(), last_failure_at=NOW(),
			last_error=CASE WHEN last_error='' THEN 'processing interrupted by application restart' ELSE LEFT(last_error,1000) END,
			updated_at=NOW()
		WHERE state='processing'`)
	if err != nil {
		return fmt.Errorf("recover interrupted source jobs: %w", err)
	}
	return nil
}

func (s *Store) SeedSources(ctx context.Context, cfg config.Config) error {
	if !s.Enabled() {
		return nil
	}
	var count int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sources`).Scan(&count); err != nil {
		return err
	}
	if count != 0 || len(cfg.Sources) == 0 {
		return nil
	}
	return s.ReplaceSources(ctx, cfg)
}

func (s *Store) LoadConfig(ctx context.Context) (config.Config, error) {
	if !s.Enabled() {
		return config.Config{}, fmt.Errorf("PostgreSQL persistence is not configured")
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id,title,url,group_name,full_text,fulltext_plugin,selector,plugin,bilingual
		FROM sources WHERE enabled=TRUE ORDER BY id`)
	if err != nil {
		return config.Config{}, err
	}
	defer rows.Close()
	var cfg config.Config
	for rows.Next() {
		var src config.Source
		if err := rows.Scan(&src.ID, &src.Title, &src.URL, &src.Group, &src.FullText, &src.FullTextPlugin, &src.Selector, &src.Plugin, &src.Bilingual); err != nil {
			return config.Config{}, err
		}
		cfg.Sources = append(cfg.Sources, src)
	}
	return cfg, rows.Err()
}

func (s *Store) ReplaceSources(ctx context.Context, cfg config.Config) error {
	if !s.Enabled() {
		return fmt.Errorf("PostgreSQL persistence is not configured")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	keep := make(map[string]bool, len(cfg.Sources))
	for _, src := range cfg.Sources {
		keep[src.ID] = true
		_, err := tx.ExecContext(ctx, `
			INSERT INTO sources(id,title,url,group_name,full_text,fulltext_plugin,selector,plugin,bilingual,enabled,updated_at)
			VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,TRUE,NOW())
			ON CONFLICT(id) DO UPDATE SET
				title=EXCLUDED.title,url=EXCLUDED.url,group_name=EXCLUDED.group_name,
				full_text=EXCLUDED.full_text,fulltext_plugin=EXCLUDED.fulltext_plugin,
				selector=EXCLUDED.selector,plugin=EXCLUDED.plugin,
				bilingual=EXCLUDED.bilingual,enabled=TRUE,updated_at=NOW()`,
			clip(src.ID, 64), clip(src.Title, 512), clip(src.URL, 2048), clip(src.Group, 128), src.FullText,
			clip(src.FullTextPlugin, 128), clip(src.Selector, 512), clip(src.Plugin, 128), src.Bilingual)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO source_state(source_id) VALUES($1) ON CONFLICT(source_id) DO NOTHING`, src.ID); err != nil {
			return err
		}
	}
	rows, err := tx.QueryContext(ctx, `SELECT id FROM sources`)
	if err != nil {
		return err
	}
	var remove []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		if !keep[id] {
			remove = append(remove, id)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range remove {
		if _, err := tx.ExecContext(ctx, `DELETE FROM sources WHERE id=$1`, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) ListSourceStates(ctx context.Context) (map[string]SourceState, error) {
	out := map[string]SourceState{}
	if !s.Enabled() {
		return out, nil
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT source_id,state,site_url,last_started_at,last_success_at,last_failure_at,retry_at,ready_until,last_error,item_count
		FROM source_state ORDER BY source_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var st SourceState
		var started, success, failure, retry, ready sql.NullTime
		if err := rows.Scan(&st.SourceID, &st.State, &st.SiteURL, &started, &success, &failure, &retry, &ready, &st.LastError, &st.ItemCount); err != nil {
			return nil, err
		}
		st.LastStartedAt = timePtr(started)
		st.LastSuccessAt = timePtr(success)
		st.LastFailureAt = timePtr(failure)
		st.RetryAt = timePtr(retry)
		st.ReadyUntil = timePtr(ready)
		out[st.SourceID] = st
	}
	return out, rows.Err()
}

func (s *Store) LoadProcessedSource(ctx context.Context, sourceID string) (ProcessedSnapshot, error) {
	if !s.Enabled() {
		return ProcessedSnapshot{}, fmt.Errorf("PostgreSQL persistence is not configured")
	}
	var snap ProcessedSnapshot
	var siteURL, lastErr string
	var started, retry, ready sql.NullTime
	err := s.db.QueryRowContext(ctx, `
		SELECT state,site_url,last_started_at,retry_at,ready_until,last_error
		FROM source_state WHERE source_id=$1`, sourceID).
		Scan(&snap.State, &siteURL, &started, &retry, &ready, &lastErr)
	if err == sql.ErrNoRows {
		return ProcessedSnapshot{}, nil
	}
	if err != nil {
		return ProcessedSnapshot{}, err
	}
	snap.LastStartedAt = timeValue(started)
	snap.ReadyUntil = timeValue(ready)
	snap.RetryAt = timeValue(retry)
	snap.LastError = lastErr
	snap.Parsed.SiteURL = siteURL
	// Bodies are intentionally not persisted. A previous successful run is
	// informational only; after restart the first request rebuilds the content.
	snap.HasReady = false
	return snap, nil
}

func (s *Store) MarkProcessing(ctx context.Context, sourceID string) error {
	if !s.Enabled() {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO source_state(source_id,state,last_started_at,last_error,updated_at)
		VALUES($1,'processing',NOW(),'',NOW())
		ON CONFLICT(source_id) DO UPDATE SET state='processing',last_started_at=NOW(),last_error='',updated_at=NOW()`, sourceID)
	return err
}

func (s *Store) MarkFailed(ctx context.Context, sourceID, message string, retryDelay time.Duration) error {
	if !s.Enabled() {
		return nil
	}
	if retryDelay < 0 {
		retryDelay = 0
	}
	retryAt := time.Now().UTC().Add(retryDelay)
	_, err := s.db.ExecContext(ctx, `
		UPDATE source_state SET state='failed',last_failure_at=NOW(),retry_at=$2,last_error=$3,updated_at=NOW()
		WHERE source_id=$1`, sourceID, retryAt, clip(message, maxStoredError))
	return err
}

// SaveProcessedSource persists only metadata and hashes. The article body and
// translated text remain in Render memory and are never written to PostgreSQL.
func (s *Store) SaveProcessedSource(ctx context.Context, src config.Source, parsed feed.Parsed, readyUntil time.Time) error {
	if !s.Enabled() {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, it := range parsed.Items {
		fulltextState := "skipped"
		if src.FullText {
			fulltextState = "ready"
		}
		translationState := "skipped"
		if src.Bilingual && strings.Contains(it.Content, "feverbridge-bilingual") {
			translationState = "ready"
		}
		hash := sha256.Sum256([]byte(it.Content))
		_, err := tx.ExecContext(ctx, `
			INSERT INTO feed_items(source_id,item_id,feed_id,url,title,published_at,content_hash,content_bytes,fulltext_state,translation_state,last_seen_at)
			VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,NOW())
			ON CONFLICT(source_id,item_id) DO UPDATE SET
				feed_id=EXCLUDED.feed_id,url=EXCLUDED.url,title=EXCLUDED.title,
				published_at=EXCLUDED.published_at,content_hash=EXCLUDED.content_hash,
				content_bytes=EXCLUDED.content_bytes,fulltext_state=EXCLUDED.fulltext_state,
				translation_state=EXCLUDED.translation_state,last_seen_at=NOW()`,
			src.ID, it.ID, it.FeedID, clip(it.URL, 2048), clip(it.Title, 512), it.Published,
			hex.EncodeToString(hash[:]), len([]byte(it.Content)), fulltextState, translationState)
		if err != nil {
			return err
		}
	}
	if err := pruneSourceReadItems(ctx, tx, src.ID); err != nil {
		return err
	}
	if err := pruneOldItemStates(ctx, tx); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO source_state(source_id,state,site_url,last_success_at,retry_at,ready_until,last_error,item_count,updated_at)
		VALUES($1,'ready',$2,NOW(),NULL,$3,'',$4,NOW())
		ON CONFLICT(source_id) DO UPDATE SET state='ready',site_url=EXCLUDED.site_url,
			last_success_at=NOW(),retry_at=NULL,ready_until=EXCLUDED.ready_until,last_error='',item_count=EXCLUDED.item_count,updated_at=NOW()`,
		src.ID, clip(parsed.SiteURL, 2048), readyUntil, len(parsed.Items)); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) SetItemState(ctx context.Context, sourceID string, itemID int64, isRead, isSaved bool) error {
	if !s.Enabled() {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO item_state(source_id,item_id,is_read,is_saved,updated_at)
		VALUES($1,$2,$3,$4,NOW())
		ON CONFLICT(source_id,item_id) DO UPDATE SET is_read=EXCLUDED.is_read,is_saved=EXCLUDED.is_saved,updated_at=NOW()`,
		sourceID, itemID, isRead, isSaved)
	return err
}

func timePtr(v sql.NullTime) *time.Time {
	if !v.Valid {
		return nil
	}
	t := v.Time.UTC()
	return &t
}

func timeValue(v sql.NullTime) time.Time {
	if !v.Valid {
		return time.Time{}
	}
	return v.Time.UTC()
}

func clip(v string, max int) string {
	v = strings.TrimSpace(v)
	if max <= 0 {
		return ""
	}
	r := []rune(v)
	if len(r) <= max {
		return v
	}
	return string(r[:max])
}
