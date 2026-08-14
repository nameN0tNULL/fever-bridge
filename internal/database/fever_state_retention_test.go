package database

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/nameN0tNULL/fever-bridge/internal/config"
	"github.com/nameN0tNULL/fever-bridge/internal/feed"
)

func TestFeverReadStateOutlivesRetentionWhileItemIsIndexed(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is not configured")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	s, err := Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.db.ExecContext(ctx, `TRUNCATE item_state, feed_items, source_state, sources CASCADE`); err != nil {
		t.Fatal(err)
	}

	src := config.Source{ID: "sample", Title: "Sample", URL: "https://example.com/feed.xml", Group: "Test"}
	if err := s.ReplaceSources(ctx, config.Config{Sources: []config.Source{src}}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	parsed := feed.Parsed{Items: []feed.Item{{
		ID: 401, FeedID: 10, Title: "long-lived", URL: "https://example.com/401",
		Content: "body", Published: now.AddDate(0, 0, -120),
	}}}
	if err := s.RememberFeedItems(ctx, src, parsed); err != nil {
		t.Fatal(err)
	}
	if changed, err := s.SetItemReadByID(ctx, 401, true); err != nil || !changed {
		t.Fatalf("mark read changed=%v err=%v", changed, err)
	}
	oldState := now.AddDate(0, 0, -(readStateRetentionDays + 2))
	if _, err := s.db.ExecContext(ctx, `UPDATE item_state SET updated_at=$1 WHERE source_id='sample' AND item_id=401`, oldState); err != nil {
		t.Fatal(err)
	}

	// The article is still present in the feed index, so its explicit read state
	// must survive even though updated_at is older than the state-retention age.
	if err := s.Prune(ctx); err != nil {
		t.Fatal(err)
	}
	st := mustState(t, s, ctx, 401)
	if !st.IsRead {
		t.Fatalf("state = %#v, want read=true", st)
	}
	if ids := mustUnreadIDs(t, s, ctx); len(ids) != 0 {
		t.Fatalf("unread ids = %v, want none", ids)
	}

	// Once the read+unsaved item metadata itself is old enough to be pruned,
	// the old orphaned state is eligible for cleanup too.
	oldSeen := now.AddDate(0, 0, -(itemRetentionDays + 2))
	if _, err := s.db.ExecContext(ctx, `UPDATE feed_items SET last_seen_at=$1 WHERE source_id='sample' AND item_id=401`, oldSeen); err != nil {
		t.Fatal(err)
	}
	if err := s.Prune(ctx); err != nil {
		t.Fatal(err)
	}
	var stateCount int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM item_state WHERE source_id='sample' AND item_id=401`).Scan(&stateCount); err != nil {
		t.Fatal(err)
	}
	if stateCount != 0 {
		t.Fatalf("stateCount = %d, want 0 after metadata is pruned", stateCount)
	}
}
