package database

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/nameN0tNULL/fever-bridge/internal/config"
	"github.com/nameN0tNULL/fever-bridge/internal/feed"
)

type ItemState struct {
	ItemID  int64
	IsRead  bool
	IsSaved bool
}

// RememberFeedItems stores the lightweight item identity/index metadata needed
// by Fever sync. New items are unread by default. Existing item state is never
// overwritten by a refresh.
func (s *Store) RememberFeedItems(ctx context.Context, src config.Source, parsed feed.Parsed) error {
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
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO feed_items(source_id,item_id,feed_id,url,title,published_at,content_hash,content_bytes,fulltext_state,translation_state,last_seen_at)
			VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,NOW())
			ON CONFLICT(source_id,item_id) DO UPDATE SET
				feed_id=EXCLUDED.feed_id,url=EXCLUDED.url,title=EXCLUDED.title,
				published_at=EXCLUDED.published_at,content_hash=EXCLUDED.content_hash,
				content_bytes=EXCLUDED.content_bytes,fulltext_state=EXCLUDED.fulltext_state,
				translation_state=EXCLUDED.translation_state,last_seen_at=NOW()`,
			src.ID, it.ID, it.FeedID, clip(it.URL, 2048), clip(it.Title, 512), it.Published,
			hex.EncodeToString(hash[:]), len([]byte(it.Content)), fulltextState, translationState); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO item_state(source_id,item_id,is_read,is_saved,updated_at)
			VALUES($1,$2,FALSE,FALSE,NOW())
			ON CONFLICT(source_id,item_id) DO NOTHING`, src.ID, it.ID); err != nil {
			return err
		}
	}

	if err := pruneSourceReadItems(ctx, tx, src.ID); err != nil {
		return err
	}
	if err := pruneOldItemStates(ctx, tx); err != nil {
		return err
	}
	return tx.Commit()
}

// ItemStates returns explicit Fever state for a set of item IDs. Missing rows
// mean the item is unread and unsaved, which is Fever's default for new items.
func (s *Store) ItemStates(ctx context.Context, itemIDs []int64) (map[int64]ItemState, error) {
	out := make(map[int64]ItemState, len(itemIDs))
	if !s.Enabled() || len(itemIDs) == 0 {
		return out, nil
	}
	placeholders := make([]string, 0, len(itemIDs))
	args := make([]any, 0, len(itemIDs))
	for i, id := range itemIDs {
		placeholders = append(placeholders, fmt.Sprintf("$%d", i+1))
		args = append(args, id)
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT item_id,is_read,is_saved
		FROM item_state
		WHERE item_id IN (`+strings.Join(placeholders, ",")+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var st ItemState
		if err := rows.Scan(&st.ItemID, &st.IsRead, &st.IsSaved); err != nil {
			return nil, err
		}
		out[st.ItemID] = st
	}
	return out, rows.Err()
}

func (s *Store) UnreadItemIDs(ctx context.Context) ([]int64, error) {
	if !s.Enabled() {
		return nil, nil
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT DISTINCT f.item_id
		FROM feed_items f
		LEFT JOIN item_state s ON s.source_id=f.source_id AND s.item_id=f.item_id
		WHERE COALESCE(s.is_read,FALSE)=FALSE
		ORDER BY f.item_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (s *Store) SavedItemIDs(ctx context.Context) ([]int64, error) {
	if !s.Enabled() {
		return nil, nil
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT DISTINCT item_id FROM item_state
		WHERE is_saved=TRUE
		ORDER BY item_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (s *Store) SetItemReadByID(ctx context.Context, itemID int64, isRead bool) (bool, error) {
	if !s.Enabled() {
		return false, nil
	}
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO item_state(source_id,item_id,is_read,is_saved,updated_at)
		SELECT source_id,item_id,$2,FALSE,NOW() FROM feed_items WHERE item_id=$1
		ON CONFLICT(source_id,item_id) DO UPDATE SET is_read=EXCLUDED.is_read,updated_at=NOW()`, itemID, isRead)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

func (s *Store) SetItemSavedByID(ctx context.Context, itemID int64, isSaved bool) (bool, error) {
	if !s.Enabled() {
		return false, nil
	}
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO item_state(source_id,item_id,is_read,is_saved,updated_at)
		SELECT source_id,item_id,FALSE,$2,NOW() FROM feed_items WHERE item_id=$1
		ON CONFLICT(source_id,item_id) DO UPDATE SET is_saved=EXCLUDED.is_saved,updated_at=NOW()`, itemID, isSaved)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// MarkSourcesReadBefore implements Fever's feed/group mark-as-read boundary.
// first_seen_at is used instead of published_at so an old-dated article first
// discovered after the client's last items request is not accidentally marked.
func (s *Store) MarkSourcesReadBefore(ctx context.Context, sourceIDs []string, before time.Time) error {
	if !s.Enabled() || len(sourceIDs) == 0 || before.IsZero() {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, sourceID := range sourceIDs {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO item_state(source_id,item_id,is_read,is_saved,updated_at)
			SELECT source_id,item_id,TRUE,FALSE,NOW()
			FROM feed_items
			WHERE source_id=$1 AND first_seen_at <= $2
			ON CONFLICT(source_id,item_id) DO UPDATE SET is_read=TRUE,updated_at=NOW()`, sourceID, before.UTC()); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func pruneSourceReadItems(ctx context.Context, tx *sql.Tx, sourceID string) error {
	if _, err := tx.ExecContext(ctx, fmt.Sprintf(`
		DELETE FROM feed_items f
		WHERE f.source_id=$1 AND f.last_seen_at < NOW() - INTERVAL '%d days'
		AND EXISTS (
			SELECT 1 FROM item_state s
			WHERE s.source_id=f.source_id AND s.item_id=f.item_id
			AND s.is_read=TRUE AND s.is_saved=FALSE
		)`, itemRetentionDays), sourceID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM feed_items f WHERE f.source_id=$1 AND f.item_id IN (
			SELECT fi.item_id FROM feed_items fi
			JOIN item_state s ON s.source_id=fi.source_id AND s.item_id=fi.item_id
			WHERE fi.source_id=$1 AND s.is_read=TRUE AND s.is_saved=FALSE
			ORDER BY fi.published_at DESC,fi.item_id DESC OFFSET $2
		)`, sourceID, maxItemsPerSource); err != nil {
		return err
	}
	return nil
}

// Old read state is only disposable after its item metadata is gone. Otherwise
// a long-lived feed entry could become unread again merely because the state's
// updated_at crossed the retention window.
func pruneOldItemStates(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, fmt.Sprintf(`
		DELETE FROM item_state s
		WHERE s.is_saved=FALSE
		AND s.updated_at < NOW() - INTERVAL '%d days'
		AND NOT EXISTS (
			SELECT 1 FROM feed_items f
			WHERE f.source_id=s.source_id AND f.item_id=s.item_id
		)`, readStateRetentionDays))
	return err
}
