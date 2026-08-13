package feed

import (
	"testing"
	"time"
)

func TestStableItemID(t *testing.T) {
	ts := time.Date(2026, 8, 13, 12, 0, 0, 0, time.UTC)
	a := StableItemID(ts, "feed", "guid")
	b := StableItemID(ts, "feed", "guid")
	if a != b {
		t.Fatalf("not stable: %d != %d", a, b)
	}
	if a <= 0 || a > 9007199254740991 {
		t.Fatalf("unsafe id: %d", a)
	}
}

func TestParseRSS(t *testing.T) {
	raw := []byte(`<?xml version="1.0"?><rss version="2.0"><channel><title>T</title><link>https://example.com/</link><item><title>A</title><link>https://example.com/a</link><guid>a</guid><pubDate>Thu, 13 Aug 2026 12:00:00 +0000</pubDate><description>Hello</description></item></channel></rss>`)
	p, err := Parse(raw, "x", "https://example.com/feed.xml")
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Items) != 1 || p.Items[0].Title != "A" {
		t.Fatalf("unexpected parse: %#v", p)
	}
}
