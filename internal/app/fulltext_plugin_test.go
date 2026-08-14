package app

import (
	"testing"

	"github.com/nameN0tNULL/fever-bridge/internal/config"
)

func TestSelectedFulltextPluginUsesSourceOverride(t *testing.T) {
	src := config.Source{FullText: true, FullTextPlugin: "morss-lite"}
	if got := selectedFulltextPlugin(src); got != "morss-lite" {
		t.Fatalf("selected plugin=%q, want morss-lite", got)
	}
}

func TestSourceJobKeyChangesWithFulltextPlugin(t *testing.T) {
	base := config.Source{
		ID: "example", URL: "https://example.com/feed.xml",
		FullText: true, FullTextPlugin: "morss-lite", Selector: "article",
	}
	changed := base
	changed.FullTextPlugin = "other-extractor"
	if sourceJobKey(base) == sourceJobKey(changed) {
		t.Fatal("fulltext plugin change did not invalidate source job key")
	}
}
