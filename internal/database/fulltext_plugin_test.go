package database

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/nameN0tNULL/fever-bridge/internal/config"
)

func TestPostgreSQLPersistsFulltextPlugin(t *testing.T) {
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
		ID: "morss", Title: "Morss", URL: "https://example.com/feed.xml", Group: "Test",
		FullText: true, FullTextPlugin: "morss-lite", Selector: ".article-body",
	}}}
	if err := s.ReplaceSources(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	loaded, err := s.LoadConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Sources) != 1 {
		t.Fatalf("sources=%d, want 1", len(loaded.Sources))
	}
	got := loaded.Sources[0]
	if got.FullTextPlugin != "morss-lite" || got.Selector != ".article-body" || !got.FullText {
		t.Fatalf("loaded source=%#v", got)
	}
}
