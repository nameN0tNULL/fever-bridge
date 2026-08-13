package reutersradar

import (
	"context"
	"fmt"
	"html"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/nameN0tNULL/fever-bridge/internal/config"
	"github.com/nameN0tNULL/fever-bridge/internal/feed"
	"github.com/nameN0tNULL/fever-bridge/internal/sourceplugins"
)

type plugin struct{}

type providerResult struct {
	items []feed.Item
	err   error
}

func (plugin) ID() string { return "reuters-radar" }

func init() { sourceplugins.Register(plugin{}) }

func (plugin) Load(ctx context.Context, src config.Source, fetcher sourceplugins.Fetcher) (feed.Parsed, error) {
	gdeltCh := make(chan providerResult, 1)
	googleCh := make(chan providerResult, 1)
	go func() {
		items, err := loadGDELT(ctx, src, fetcher)
		gdeltCh <- providerResult{items: items, err: err}
	}()
	go func() {
		items, err := loadGoogleNews(ctx, src, fetcher)
		googleCh <- providerResult{items: items, err: err}
	}()

	gdelt := <-gdeltCh
	google := <-googleCh
	merged := mergeItems(src.ID, gdelt.items, google.items)
	if len(merged) == 0 {
		return feed.Parsed{}, fmt.Errorf("Reuters Radar unavailable: GDELT: %v; Google News: %v", gdelt.err, google.err)
	}
	return feed.Parsed{Title: src.Title, SiteURL: src.URL, Items: merged}, nil
}

func mergeItems(sourceID string, primary, fallback []feed.Item) []feed.Item {
	byKey := make(map[string]feed.Item, len(primary)+len(fallback))
	for _, it := range fallback {
		byKey[itemKey(it)] = it
	}
	for _, it := range primary {
		// Prefer GDELT because it normally exposes the publisher URL directly.
		byKey[itemKey(it)] = it
	}
	out := make([]feed.Item, 0, len(byKey))
	for _, it := range byKey {
		guid := it.URL
		if guid == "" {
			guid = normalizeTitle(it.Title)
		}
		it.FeedID = feed.StableFeedID(sourceID)
		it.ID = feed.StableItemID(it.Published, sourceID, guid)
		out = append(out, it)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Published.Equal(out[j].Published) {
			return out[i].URL < out[j].URL
		}
		return out[i].Published.Before(out[j].Published)
	})
	// Keep the free, on-demand feed lightweight. The newest 30 items are enough
	// for a radar feed and avoid translating dozens of stale headlines per cold start.
	if len(out) > 30 {
		out = out[len(out)-30:]
	}
	return out
}

func itemKey(it feed.Item) string {
	// Cross-provider dedupe must use the headline first because Google News
	// exposes its own redirect URL while GDELT normally exposes reuters.com.
	if title := normalizeTitle(it.Title); title != "" {
		return "title:" + title
	}
	if u, err := url.Parse(it.URL); err == nil {
		u.RawQuery = ""
		u.Fragment = ""
		return "url:" + strings.TrimRight(strings.ToLower(u.String()), "/")
	}
	return "url:" + strings.ToLower(strings.TrimSpace(it.URL))
}

func normalizeTitle(s string) string {
	s = strings.TrimSpace(html.UnescapeString(s))
	for _, suffix := range []string{" - Reuters", " | Reuters"} {
		s = strings.TrimSuffix(s, suffix)
	}
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

func cleanTitle(s string) string {
	s = strings.TrimSpace(html.UnescapeString(s))
	s = strings.TrimSuffix(s, " - Reuters")
	s = strings.TrimSuffix(s, " | Reuters")
	return strings.TrimSpace(s)
}

func isReutersHost(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	return host == "reuters.com" || strings.HasSuffix(host, ".reuters.com")
}

func radarContent(provider, title, link string, published time.Time) string {
	var b strings.Builder
	b.WriteString(`<div class="feverbridge-radar"><p><strong>Reuters Radar</strong> · `)
	b.WriteString(html.EscapeString(provider))
	b.WriteString(`</p><p>`)
	b.WriteString(html.EscapeString(title))
	b.WriteString(`</p>`)
	if !published.IsZero() {
		b.WriteString(`<p><small>Discovered: `)
		b.WriteString(html.EscapeString(published.UTC().Format(time.RFC3339)))
		b.WriteString(`</small></p>`)
	}
	if link != "" {
		b.WriteString(`<p><a href="`)
		b.WriteString(html.EscapeString(link))
		b.WriteString(`">Read on Reuters / source link →</a></p>`)
	}
	b.WriteString(`<p><small>This feed contains discovery metadata, not a mirrored Reuters article body.</small></p></div>`)
	return b.String()
}
