package ycnews

import (
	"context"
	"net/url"
	"sort"
	"strings"
	"sync"

	"github.com/nameN0tNULL/fever-bridge/internal/config"
	"github.com/nameN0tNULL/fever-bridge/internal/feed"
	"github.com/nameN0tNULL/fever-bridge/internal/fulltext"
	"github.com/nameN0tNULL/fever-bridge/internal/sourceplugins"
)

const maxItems = 20

type plugin struct{}

type result struct {
	index int
	item  feed.Item
}

func (plugin) ID() string { return "yc-news-fulltext" }

func init() { sourceplugins.Register(plugin{}) }

func (plugin) Load(ctx context.Context, src config.Source, fetcher sourceplugins.Fetcher) (feed.Parsed, error) {
	data, finalURL, err := fetcher.Get(ctx, src.URL)
	if err != nil {
		return feed.Parsed{}, err
	}
	parsed, err := feed.Parse(data, src.ID, finalURL)
	if err != nil {
		return feed.Parsed{}, err
	}
	if src.Title != "" {
		parsed.Title = src.Title
	}
	if len(parsed.Items) > maxItems {
		parsed.Items = append([]feed.Item(nil), parsed.Items[len(parsed.Items)-maxItems:]...)
	}
	if src.FullText {
		parsed.Items = loadFullText(ctx, parsed.Items, fetcher)
	}
	sort.Slice(parsed.Items, func(i, j int) bool {
		if parsed.Items[i].Published.Equal(parsed.Items[j].Published) {
			return parsed.Items[i].URL < parsed.Items[j].URL
		}
		return parsed.Items[i].Published.Before(parsed.Items[j].Published)
	})
	return parsed, nil
}

func loadFullText(ctx context.Context, items []feed.Item, fetcher sourceplugins.Fetcher) []feed.Item {
	out := append([]feed.Item(nil), items...)
	jobs := make(chan int)
	results := make(chan result, len(items))
	workers := 6
	if len(items) < workers {
		workers = len(items)
	}
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				it := items[i]
				it.FullTextState="failed"
				if shouldFetchArticle(it.URL) {
					if data, finalURL, err := fetcher.Get(ctx, it.URL); err == nil {
						if body := strings.TrimSpace(fulltext.Extract(data, finalURL)); body != "" {
							it.Content = body
							it.FullTextState="ready"
						}
						it.URL = finalURL
						if it.GUID == "" {
							it.GUID = finalURL
						}
					}
				}
				if !shouldFetchArticle(it.URL)&&it.FullTextState!="ready" {it.FullTextState="source_only"}
				results <- result{index: i, item: it}
			}
		}()
	}
	go func() {
		for i := range items {
			jobs <- i
		}
		close(jobs)
		wg.Wait()
		close(results)
	}()
	for r := range results {
		out[r.index] = r.item
	}
	return out
}

func shouldFetchArticle(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	return host != "news.ycombinator.com"
}
