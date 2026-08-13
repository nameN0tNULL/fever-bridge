package reutersradar

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/nameN0tNULL/fever-bridge/internal/config"
)

type fakeFetcher struct{}

func (fakeFetcher) Get(_ context.Context, u string) ([]byte, string, error) {
	if strings.Contains(u, "api.gdeltproject.org") {
		return []byte(`{"articles":[{"url":"https://www.reuters.com/world/china/example-story-2026-08-13/","title":"Example China story","seendate":"20260813T100000Z","domain":"reuters.com","language":"English"}]}`), u, nil
	}
	if strings.Contains(u, "news.google.com") {
		return []byte(`<?xml version="1.0"?><rss version="2.0"><channel><title>Google News</title><link>https://news.google.com/</link><item><title>Example China story - Reuters</title><link>https://news.google.com/rss/articles/example</link><guid>google-example</guid><pubDate>Thu, 13 Aug 2026 10:00:00 GMT</pubDate></item><item><title>Second Reuters China story - Reuters</title><link>https://news.google.com/rss/articles/second</link><guid>google-second</guid><pubDate>Thu, 13 Aug 2026 10:05:00 GMT</pubDate></item></channel></rss>`), u, nil
	}
	return nil, "", fmt.Errorf("unexpected URL %s", u)
}

func TestLoadMergesProviders(t *testing.T) {
	src := config.Source{ID: "reuters-china", Title: "Reuters China", URL: "https://www.reuters.com/world/china/", Plugin: "reuters-radar"}
	parsed, err := (plugin{}).Load(context.Background(), src, fakeFetcher{})
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed.Items) != 2 {
		t.Fatalf("got %d items, want 2", len(parsed.Items))
	}
	if parsed.Items[0].FeedID == 0 || parsed.Items[1].FeedID == 0 {
		t.Fatal("feed IDs must be set")
	}
	foundDirectReuters := false
	for _, it := range parsed.Items {
		if strings.Contains(it.URL, "reuters.com/world/china/example-story") {
			foundDirectReuters = true
		}
	}
	if !foundDirectReuters {
		t.Fatal("expected GDELT direct Reuters URL to win duplicate")
	}
}

func TestParseGDELTDate(t *testing.T) {
	if got := parseGDELTDate("20260813T100000Z"); got.Year() != 2026 || got.Month() != 8 || got.Day() != 13 {
		t.Fatalf("unexpected date: %v", got)
	}
}
