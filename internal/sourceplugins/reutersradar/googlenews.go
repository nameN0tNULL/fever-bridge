package reutersradar

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"github.com/nameN0tNULL/fever-bridge/internal/config"
	"github.com/nameN0tNULL/fever-bridge/internal/feed"
	"github.com/nameN0tNULL/fever-bridge/internal/sourceplugins"
)

const googleNewsEndpoint = "https://news.google.com/rss/search"

func loadGoogleNews(ctx context.Context, src config.Source, fetcher sourceplugins.Fetcher) ([]feed.Item, error) {
	q := url.Values{}
	q.Set("q", `site:reuters.com (China OR Beijing OR Shanghai OR Shenzhen OR Taiwan OR "Hong Kong" OR "Xi Jinping" OR yuan OR semiconductor)`)
	q.Set("hl", "en-US")
	q.Set("gl", "US")
	q.Set("ceid", "US:en")
	endpoint := googleNewsEndpoint + "?" + q.Encode()
	data, finalURL, err := fetcher.Get(ctx, endpoint)
	if err != nil {
		return nil, err
	}
	parsed, err := feed.Parse(data, src.ID, finalURL)
	if err != nil {
		return nil, fmt.Errorf("parse Google News RSS: %w", err)
	}
	out := make([]feed.Item, 0, len(parsed.Items))
	for _, it := range parsed.Items {
		if !strings.Contains(strings.ToLower(it.Title), "reuters") {
			continue
		}
		it.Title = cleanTitle(it.Title)
		if it.Title == "" {
			continue
		}
		it.Author = "Reuters"
		it.Content = radarContent("Google News fallback", it.Title, it.URL, it.Published)
		out = append(out, it)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("Google News returned no Reuters China matches")
	}
	return out, nil
}
