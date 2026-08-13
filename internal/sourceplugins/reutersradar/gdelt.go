package reutersradar

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/nameN0tNULL/fever-bridge/internal/config"
	"github.com/nameN0tNULL/fever-bridge/internal/feed"
	"github.com/nameN0tNULL/fever-bridge/internal/sourceplugins"
)

const gdeltEndpoint = "https://api.gdeltproject.org/api/v2/doc/doc"

const chinaQuery = `domain:reuters.com (China OR Beijing OR Shanghai OR Shenzhen OR Taiwan OR "Hong Kong" OR "Xi Jinping" OR yuan OR "Chinese economy" OR trade OR semiconductor OR semiconductors)`

type gdeltResponse struct {
	Articles []gdeltArticle `json:"articles"`
}

type gdeltArticle struct {
	URL           string `json:"url"`
	URLMobile     string `json:"url_mobile"`
	Title         string `json:"title"`
	SeenDate      string `json:"seendate"`
	SocialImage   string `json:"socialimage"`
	Domain        string `json:"domain"`
	Language      string `json:"language"`
	SourceCountry string `json:"sourcecountry"`
}

func loadGDELT(ctx context.Context, src config.Source, fetcher sourceplugins.Fetcher) ([]feed.Item, error) {
	q := url.Values{}
	q.Set("query", chinaQuery)
	q.Set("mode", "artlist")
	q.Set("maxrecords", "75")
	q.Set("timespan", "24h")
	q.Set("sort", "datedesc")
	q.Set("format", "json")
	data, _, err := fetcher.Get(ctx, gdeltEndpoint+"?"+q.Encode())
	if err != nil {
		return nil, err
	}
	var doc gdeltResponse
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("decode GDELT: %w", err)
	}
	out := make([]feed.Item, 0, len(doc.Articles))
	for _, a := range doc.Articles {
		articleURL := strings.TrimSpace(a.URL)
		u, err := url.Parse(articleURL)
		if err != nil || !isReutersHost(u.Hostname()) {
			continue
		}
		title := cleanTitle(a.Title)
		if title == "" {
			continue
		}
		published := parseGDELTDate(a.SeenDate)
		guid := articleURL
		out = append(out, feed.Item{
			ID:        feed.StableItemID(published, src.ID, guid),
			FeedID:    feed.StableFeedID(src.ID),
			Title:     title,
			Author:    "Reuters",
			URL:       articleURL,
			GUID:      guid,
			Content:   radarContent("GDELT", title, articleURL, published),
			Published: published,
		})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("GDELT returned no Reuters China matches")
	}
	return out, nil
}

func parseGDELTDate(s string) time.Time {
	s = strings.TrimSpace(s)
	for _, layout := range []string{"20060102T150405Z", "20060102T150405", time.RFC3339, time.RFC3339Nano} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC()
		}
	}
	return time.Unix(1, 0).UTC()
}
