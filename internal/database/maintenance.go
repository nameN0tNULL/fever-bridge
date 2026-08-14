package database

import (
	"context"
	"fmt"
)

type StorageStats struct {
	DatabaseBytes  int64 `json:"database_bytes"`
	SourcesBytes   int64 `json:"sources_bytes"`
	StateBytes     int64 `json:"source_state_bytes"`
	ItemsBytes     int64 `json:"feed_items_bytes"`
	ItemStateBytes int64 `json:"item_state_bytes"`
	Sources        int64 `json:"sources"`
	FeedItems      int64 `json:"feed_items"`
	ItemStates     int64 `json:"item_states"`
}

// Prune enforces the storage policy even after long periods without requests.
// Unread and saved Fever items are exempt from metadata pruning so a client can
// refresh without losing items it has not consumed yet. Article bodies are
// never stored in PostgreSQL in the first place.
func (s *Store) Prune(ctx context.Context) error {
	if !s.Enabled() {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, fmt.Sprintf(`
		DELETE FROM feed_items f
		WHERE f.last_seen_at < NOW() - INTERVAL '%d days'
		AND EXISTS (
			SELECT 1 FROM item_state s
			WHERE s.source_id=f.source_id AND s.item_id=f.item_id
			AND s.is_read=TRUE AND s.is_saved=FALSE
		)`, itemRetentionDays)); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, fmt.Sprintf(`
		WITH ranked AS (
			SELECT f.source_id,f.item_id,
				ROW_NUMBER() OVER (PARTITION BY f.source_id ORDER BY f.published_at DESC,f.item_id DESC) AS rn
			FROM feed_items f
			JOIN item_state s ON s.source_id=f.source_id AND s.item_id=f.item_id
			WHERE s.is_read=TRUE AND s.is_saved=FALSE
		)
		DELETE FROM feed_items f USING ranked r
		WHERE f.source_id=r.source_id AND f.item_id=r.item_id AND r.rn > %d`, maxItemsPerSource)); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, fmt.Sprintf(`
		DELETE FROM item_state
		WHERE is_saved=FALSE AND updated_at < NOW() - INTERVAL '%d days'`, readStateRetentionDays)); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) Stats(ctx context.Context) (StorageStats, error) {
	var out StorageStats
	if !s.Enabled() {
		return out, nil
	}
	err := s.db.QueryRowContext(ctx, `
		SELECT
			pg_database_size(current_database()),
			pg_total_relation_size('sources'),
			pg_total_relation_size('source_state'),
			pg_total_relation_size('feed_items'),
			pg_total_relation_size('item_state'),
			(SELECT COUNT(*) FROM sources),
			(SELECT COUNT(*) FROM feed_items),
			(SELECT COUNT(*) FROM item_state)`).Scan(
		&out.DatabaseBytes,
		&out.SourcesBytes,
		&out.StateBytes,
		&out.ItemsBytes,
		&out.ItemStateBytes,
		&out.Sources,
		&out.FeedItems,
		&out.ItemStates,
	)
	if err != nil {
		return StorageStats{}, err
	}
	return out, nil
}
