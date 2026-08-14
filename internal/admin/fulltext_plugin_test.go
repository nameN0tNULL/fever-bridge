package admin

import (
	"testing"

	"github.com/nameN0tNULL/fever-bridge/internal/config"
)

func TestValidateSourceAllowsMorssLiteForGenericFeed(t *testing.T) {
	src := config.Source{
		ID: "example", Title: "Example", URL: "https://example.com/feed.xml",
		FullText: true, FullTextPlugin: "morss-lite",
	}
	if err := validateSource(src); err != nil {
		t.Fatalf("validateSource() error = %v", err)
	}
}

func TestValidateSourceRejectsFulltextPluginWhenDisabled(t *testing.T) {
	src := config.Source{
		ID: "example", Title: "Example", URL: "https://example.com/feed.xml",
		FullText: false, FullTextPlugin: "morss-lite",
	}
	if err := validateSource(src); err == nil {
		t.Fatal("validateSource() unexpectedly accepted fulltext plugin with full_text=false")
	}
}
