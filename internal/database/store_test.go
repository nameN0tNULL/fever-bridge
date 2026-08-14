package database

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nameN0tNULL/fever-bridge/internal/config"
	"github.com/nameN0tNULL/fever-bridge/internal/feed"
)

func TestPostgreSQLMetadataOnlyPersistence(t *testing.T) {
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

	cfg := config.Config{Sources: []config.Source{{
		ID: "sample", Title: "Sample", URL: "https://example.com/feed.xml",
		Group: "Test", FullText: true, Bilingual: true,
	}}}
	if err := s.ReplaceSources(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	loaded, err := s.LoadConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Sources) != 1 || loaded.Sources[0].ID != "sample" {
		t.Fatalf("loaded config = %#v", loaded)
	}

	longBody := `<div class="feverbridge-bilingual"><section lang="zh-CN">中文译文</section><section lang="en">` + strings.Repeat("private-body-should-not-be-stored ", 100) + `</section></div>`
	parsed := feed.Parsed{SiteURL: "https://example.com/", Items: []feed.Item{{
		ID: 12345, FeedID: 678, Title: "An article", Author: "Not persisted",
		URL: "https://example.com/article", GUID: "guid-not-persisted",
		Content: longBody, Published: time.Now().UTC(),
	}}}
	if err := s.MarkProcessing(ctx, "sample"); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveProcessedSource(ctx, cfg.Sources[0], parsed, time.Now().UTC().Add(10*time.Minute)); err != nil {
		t.Fatal(err)
	}

	var hash string
	var contentBytes int
	if err := s.db.QueryRowContext(ctx, `SELECT content_hash,content_bytes FROM feed_items WHERE source_id='sample' AND item_id=12345`).Scan(&hash, &contentBytes); err != nil {
		t.Fatal(err)
	}
	if len(hash) != 64 || contentBytes != len([]byte(longBody)) {
		t.Fatalf("metadata hash=%q bytes=%d", hash, contentBytes)
	}

	for _, forbidden := range []string{"content_html", "guid", "author"} {
		var count int
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM information_schema.columns WHERE table_schema='public' AND table_name='feed_items' AND column_name=$1`, forbidden).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Fatalf("forbidden feed_items column still exists: %s", forbidden)
		}
	}

	var bodyMatches int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM feed_items WHERE title LIKE '%private-body-should-not-be-stored%' OR url LIKE '%private-body-should-not-be-stored%'`).Scan(&bodyMatches); err != nil {
		t.Fatal(err)
	}
	if bodyMatches != 0 {
		t.Fatal("article body leaked into metadata columns")
	}

	stats, err := s.Stats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Sources != 1 || stats.FeedItems != 1 || stats.DatabaseBytes <= 0 {
		t.Fatalf("stats = %#v", stats)
	}
}

func TestPostgreSQLPruneKeepsSavedMetadata(t *testing.T) {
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
	cfg := config.Config{Sources: []config.Source{{ID: "sample", Title: "Sample", URL: "https://example.com/feed.xml", Group: "Test"}}}
	if err := s.ReplaceSources(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	old := time.Now().UTC().AddDate(0, 0, -(itemRetentionDays + 2))
	for _, row := range []struct {
		id    int64
		saved bool
	}{{1, false}, {2, true}} {
		_, err := s.db.ExecContext(ctx, `
			INSERT INTO feed_items(source_id,item_id,feed_id,url,title,published_at,last_seen_at)
			VALUES('sample',$1,10,$2,$3,$4,$4)`, row.id, "https://example.com/a", "old", old)
		if err != nil {
			t.Fatal(err)
		}
		if row.saved {
			if err := s.SetItemState(ctx, "sample", row.id, true, true); err != nil {
				t.Fatal(err)
			}
		}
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
	if len(ids) != 1 || ids[0] != 2 {
		t.Fatalf("remaining ids = %v, want saved item 2 only", ids)
	}
}
