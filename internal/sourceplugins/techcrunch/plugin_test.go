package techcrunch

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/nameN0tNULL/fever-bridge/internal/config"
	"github.com/nameN0tNULL/fever-bridge/internal/translation"
)

type fakeFetcher struct {
	responses map[string]string
	errors    map[string]error
}

func (f fakeFetcher) Get(_ context.Context, raw string) ([]byte, string, error) {
	if err := f.errors[raw]; err != nil {
		return nil, raw, err
	}
	body, ok := f.responses[raw]
	if !ok {
		return nil, raw, fmt.Errorf("unexpected URL %s", raw)
	}
	return []byte(body), raw, nil
}

func TestLoadFetchesArticleFullText(t *testing.T) {
	feedURL := "https://techcrunch.com/feed/"
	articleURL := "https://techcrunch.com/2026/08/14/example-story/"
	feed := `<?xml version="1.0"?><rss version="2.0"><channel><title>TechCrunch</title><link>https://techcrunch.com/</link><item><title>Example</title><link>` + articleURL + `</link><guid>` + articleURL + `</guid><pubDate>Fri, 14 Aug 2026 01:00:00 +0000</pubDate><description><![CDATA[<p>Short excerpt.</p>]]></description></item></channel></rss>`
	longText := strings.Repeat("This is a substantive TechCrunch article paragraph with useful reporting. ", 30)
	article := `<html><body><article><h1>Example</h1><p>` + longText + `</p></article></body></html>`
	f := fakeFetcher{responses: map[string]string{feedURL: feed, articleURL: article}}

	parsed, err := (plugin{translator: translation.Noop{}}).Load(context.Background(), config.Source{ID: "techcrunch", Title: "TechCrunch", URL: feedURL, FullText: true}, f)
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed.Items) != 1 {
		t.Fatalf("got %d items", len(parsed.Items))
	}
	content := parsed.Items[0].Content
	if !strings.Contains(content, "substantive TechCrunch article") {
		t.Fatalf("full text not extracted: %q", content)
	}
	if !strings.Contains(content, `class="feverbridge-bilingual"`) {
		t.Fatalf("bilingual wrapper missing: %q", content)
	}
}

func TestLoadKeepsFeedFullTextWithoutArticleFetch(t *testing.T) {
	feedURL := "https://techcrunch.com/feed/"
	articleURL := "https://techcrunch.com/2026/08/14/full-in-feed/"
	full := strings.Repeat("Complete feed article text. ", 80)
	feed := `<?xml version="1.0"?><rss version="2.0" xmlns:content="http://purl.org/rss/1.0/modules/content/"><channel><title>TechCrunch</title><item><title>Full</title><link>` + articleURL + `</link><guid>` + articleURL + `</guid><pubDate>Fri, 14 Aug 2026 01:00:00 +0000</pubDate><content:encoded><![CDATA[<p>` + full + `</p>]]></content:encoded></item></channel></rss>`
	f := fakeFetcher{responses: map[string]string{feedURL: feed}}

	parsed, err := (plugin{translator: translation.Noop{}}).Load(context.Background(), config.Source{ID: "techcrunch", Title: "TechCrunch", URL: feedURL, FullText: true}, f)
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed.Items) != 1 || !strings.Contains(parsed.Items[0].Content, "Complete feed article text") {
		t.Fatalf("feed full text not preserved: %#v", parsed.Items)
	}
}

func TestArticleHostValidation(t *testing.T) {
	if !isTechCrunchArticle("https://techcrunch.com/2026/08/14/story/") {
		t.Fatal("expected TechCrunch URL")
	}
	if isTechCrunchArticle("https://example.com/story") {
		t.Fatal("unexpected non-TechCrunch URL")
	}
}
