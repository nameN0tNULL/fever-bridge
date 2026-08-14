package database

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/nameN0tNULL/fever-bridge/internal/config"
	"github.com/nameN0tNULL/fever-bridge/internal/feed"
)

func TestFeverUnreadStatePersistsAcrossRefreshes(t *testing.T) {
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
	parsed := feed.Parsed{Items: []feed.Item{
		{ID: 101, FeedID: 10, Title: "one", URL: "https://example.com/1", Content: "one", Published: now.Add(-2 * time.Hour)},
		{ID: 102, FeedID: 10, Title: "two", URL: "https://example.com/2", Content: "two", Published: now.Add(-time.Hour)},
	}}
	if err := s.RememberFeedItems(ctx, src, parsed); err != nil {
		t.Fatal(err)
	}

	assertIDs(t, mustUnreadIDs(t, s, ctx), []int64{101, 102})
	if changed, err := s.SetItemReadByID(ctx, 101, true); err != nil || !changed {
		t.Fatalf("mark read changed=%v err=%v", changed, err)
	}
	assertIDs(t, mustUnreadIDs(t, s, ctx), []int64{102})

	// Refreshing the same feed must not overwrite the explicit read state.
	if err := s.RememberFeedItems(ctx, src, parsed); err != nil {
		t.Fatal(err)
	}
	assertIDs(t, mustUnreadIDs(t, s, ctx), []int64{102})

	if changed, err := s.SetItemSavedByID(ctx, 101, true); err != nil || !changed {
		t.Fatalf("save changed=%v err=%v", changed, err)
	}
	assertIDs(t, mustSavedIDs(t, s, ctx), []int64{101})
	states, err := s.ItemStates(ctx, []int64{101, 102})
	if err != nil {
		t.Fatal(err)
	}
	if !states[101].IsRead || !states[101].IsSaved {
		t.Fatalf("state 101 = %#v", states[101])
	}

	if changed, err := s.SetItemReadByID(ctx, 101, false); err != nil || !changed {
		t.Fatalf("mark unread changed=%v err=%v", changed, err)
	}
	assertIDs(t, mustUnreadIDs(t, s, ctx), []int64{101, 102})
	if !mustState(t, s, ctx, 101).IsSaved {
		t.Fatal("marking unread must preserve saved state")
	}
}

func TestFeverBulkReadUsesFirstSeenBoundary(t *testing.T) {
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
	published := time.Now().UTC().AddDate(0, 0, -30)
	parsed := feed.Parsed{Items: []feed.Item{
		{ID: 201, FeedID: 10, Title: "old-seen", URL: "https://example.com/1", Content: "one", Published: published},
		{ID: 202, FeedID: 10, Title: "new-seen-old-date", URL: "https://example.com/2", Content: "two", Published: published},
	}}
	if err := s.RememberFeedItems(ctx, src, parsed); err != nil {
		t.Fatal(err)
	}
	cutoff := time.Now().UTC().Add(-time.Minute)
	if _, err := s.db.ExecContext(ctx, `UPDATE feed_items SET first_seen_at=$2 WHERE source_id='sample' AND item_id=$1`, 201, cutoff.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE feed_items SET first_seen_at=$2 WHERE source_id='sample' AND item_id=$1`, 202, cutoff.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkSourcesReadBefore(ctx, []string{"sample"}, cutoff); err != nil {
		t.Fatal(err)
	}
	assertIDs(t, mustUnreadIDs(t, s, ctx), []int64{202})
}

func TestFeverPruneKeepsUnreadMetadata(t *testing.T) {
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
	old := time.Now().UTC().AddDate(0, 0, -(itemRetentionDays + 2))
	parsed := feed.Parsed{Items: []feed.Item{
		{ID: 301, FeedID: 10, Title: "unread", URL: "https://example.com/1", Content: "one", Published: old},
		{ID: 302, FeedID: 10, Title: "read", URL: "https://example.com/2", Content: "two", Published: old},
	}}
	if err := s.RememberFeedItems(ctx, src, parsed); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE feed_items SET last_seen_at=$1 WHERE source_id='sample'`, old); err != nil {
		t.Fatal(err)
	}
	if changed, err := s.SetItemReadByID(ctx, 302, true); err != nil || !changed {
		t.Fatalf("mark read changed=%v err=%v", changed, err)
	}
	if err := s.Prune(ctx); err != nil {
		t.Fatal(err)
	}
	var ids []int64
	rows, err := s.db.QueryContext(ctx, `SELECT item_id FROM feed_items WHERE source_id='sample' ORDER BY item_id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	assertIDs(t, ids, []int64{301})
}

func mustUnreadIDs(t *testing.T, s *Store, ctx context.Context) []int64 {
	t.Helper()
	ids, err := s.UnreadItemIDs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return ids
}

func mustSavedIDs(t *testing.T, s *Store, ctx context.Context) []int64 {
	t.Helper()
	ids, err := s.SavedItemIDs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return ids
}

func mustState(t *testing.T, s *Store, ctx context.Context, id int64) ItemState {
	t.Helper()
	states, err := s.ItemStates(ctx, []int64{id})
	if err != nil {
		t.Fatal(err)
	}
	return states[id]
}

func assertIDs(t *testing.T, got, want []int64) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("ids = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("ids = %v, want %v", got, want)
		}
	}
}
