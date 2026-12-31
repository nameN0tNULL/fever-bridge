package reuterschina

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/nameN0tNULL/fever-bridge/internal/config"
	"github.com/nameN0tNULL/fever-bridge/internal/feed"
	"github.com/nameN0tNULL/fever-bridge/internal/sourceplugins"
	_ "github.com/nameN0tNULL/fever-bridge/internal/sourceplugins/reutersradar"
	_ "github.com/nameN0tNULL/fever-bridge/internal/sourceplugins/techcrunch"
	_ "github.com/nameN0tNULL/fever-bridge/internal/sourceplugins/ycnews"
	_ "github.com/nameN0tNULL/fever-bridge/internal/sourceplugins/zaobaorealtime"
)

// Plugin adapts an operator-provided Reuters-authorized RSS/Atom source into
// FeverBridge. It intentionally does not scrape reuters.com article pages.
type Plugin struct{}

func (Plugin) ID() string { return "reuters-china" }

func (Plugin) Load(ctx context.Context, src config.Source, fetcher sourceplugins.Fetcher) (feed.Parsed, error) {
	licensedURL := strings.TrimSpace(os.Getenv("REUTERS_CHINA_AUTHORIZED_FEED_URL"))
	if licensedURL == "" {
		return feed.Parsed{}, fmt.Errorf("reuters-china requires REUTERS_CHINA_AUTHORIZED_FEED_URL from a Reuters-authorized feed/API export; public Reuters scraping is disabled")
	}
	data, finalURL, err := fetcher.Get(ctx, licensedURL)
	if err != nil {
		return feed.Parsed{}, err
	}
	parsed, err := feed.Parse(data, src.ID, finalURL)
	if err != nil {
		return feed.Parsed{}, fmt.Errorf("parse authorized Reuters China feed: %w", err)
	}
	if src.Title != "" {
		parsed.Title = src.Title
	}
	if parsed.SiteURL == "" {
		parsed.SiteURL = src.URL
	}
	for i:=range parsed.Items{parsed.Items[i].FullTextState="source_only"}
	return parsed, nil
}

func init() { sourceplugins.Register(Plugin{}) }
