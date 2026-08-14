package techcrunch

import (
	"context"
	"fmt"
	"html"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/nameN0tNULL/fever-bridge/internal/config"
	"github.com/nameN0tNULL/fever-bridge/internal/feed"
	"github.com/nameN0tNULL/fever-bridge/internal/fulltext"
	"github.com/nameN0tNULL/fever-bridge/internal/sourceplugins"
	"github.com/nameN0tNULL/fever-bridge/internal/translation"
)

const (
	maxItems          = 4
	fetchWorkers      = 4
	translationWorkers = 2
	fullTextCutoff    = 1200
)

var (
	tagRE          = regexp.MustCompile(`(?is)<[^>]+>`)
	translatorOnce sync.Once
	sharedTranslator translation.Translator
)

type plugin struct {
	translator translation.Translator
}

type result struct {
	index int
	item  feed.Item
	full  bool
	err   error
}

func (plugin) ID() string { return "techcrunch-fulltext-bilingual" }

func init() { sourceplugins.Register(plugin{}) }

func (p plugin) Load(ctx context.Context, src config.Source, fetcher sourceplugins.Fetcher) (feed.Parsed, error) {
	data, finalURL, err := fetcher.Get(ctx, src.URL)
	if err != nil {
		return feed.Parsed{}, fmt.Errorf("TechCrunch feed: %w", err)
	}
	parsed, err := feed.Parse(data, src.ID, finalURL)
	if err != nil {
		return feed.Parsed{}, fmt.Errorf("parse TechCrunch feed: %w", err)
	}
	if src.Title != "" {
		parsed.Title = src.Title
	}
	if parsed.SiteURL == "" {
		parsed.SiteURL = "https://techcrunch.com/"
	}
	if len(parsed.Items) > maxItems {
		parsed.Items = append([]feed.Item(nil), parsed.Items[len(parsed.Items)-maxItems:]...)
	}

	if src.FullText {
		var fullCount int
		parsed.Items, fullCount = loadFullText(ctx, parsed.Items, fetcher)
		if len(parsed.Items) > 0 && fullCount == 0 {
			return feed.Parsed{}, fmt.Errorf("TechCrunch full text unavailable for all %d selected item(s)", len(parsed.Items))
		}
	}

	tr := p.translator
	if tr == nil {
		translatorOnce.Do(func() { sharedTranslator = translation.FromEnv() })
		tr = sharedTranslator
	}
	if tr == nil {
		return feed.Parsed{}, fmt.Errorf("TechCrunch translation is not configured")
	}
	var translatedCount int
	parsed.Items, translatedCount, err = translateItems(ctx, parsed.Items, tr)
	if err != nil && translatedCount == 0 {
		return feed.Parsed{}, fmt.Errorf("TechCrunch translation unavailable: %w", err)
	}

	sort.Slice(parsed.Items, func(i, j int) bool {
		if parsed.Items[i].Published.Equal(parsed.Items[j].Published) {
			return parsed.Items[i].URL < parsed.Items[j].URL
		}
		return parsed.Items[i].Published.Before(parsed.Items[j].Published)
	})
	return parsed, nil
}

func loadFullText(ctx context.Context, items []feed.Item, fetcher sourceplugins.Fetcher) ([]feed.Item, int) {
	out := append([]feed.Item(nil), items...)
	jobs := make(chan int)
	results := make(chan result, len(items))
	workers := fetchWorkers
	if len(items) < workers {
		workers = len(items)
	}
	if workers == 0 {
		return out, 0
	}

	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				it := items[i]
				full := looksLikeFullText(it.Content)
				if isTechCrunchArticle(it.URL) && !full {
					if data, finalURL, err := fetcher.Get(ctx, it.URL); err == nil {
						if body := strings.TrimSpace(fulltext.Extract(data, finalURL)); looksLikeFullText(body) {
							it.Content = body
							full = true
						}
						it.URL = finalURL
						if it.GUID == "" {
							it.GUID = finalURL
						}
					}
				}
				results <- result{index: i, item: it, full: full}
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

	fullCount := 0
	for r := range results {
		out[r.index] = r.item
		if r.full {
			fullCount++
		}
	}
	return out, fullCount
}

func translateItems(ctx context.Context, items []feed.Item, tr translation.Translator) ([]feed.Item, int, error) {
	out := append([]feed.Item(nil), items...)
	jobs := make(chan int)
	results := make(chan result, len(items))
	workers := translationWorkers
	if len(items) < workers {
		workers = len(items)
	}
	if workers == 0 {
		return out, 0, nil
	}

	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				it := items[i]
				if strings.TrimSpace(it.Content) == "" {
					results <- result{index: i, item: it}
					continue
				}
				chinese, err := tr.TranslateHTML(ctx, it.Content, "en", "zh-CN")
				if err == nil {
					it.Content = translation.BilingualHTML(chinese, it.Content)
				}
				results <- result{index: i, item: it, err: err}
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

	translated := 0
	var firstErr error
	for r := range results {
		out[r.index] = r.item
		if r.err == nil && strings.Contains(r.item.Content, `class="feverbridge-bilingual"`) {
			translated++
		}
		if firstErr == nil && r.err != nil {
			firstErr = r.err
		}
	}
	return out, translated, firstErr
}

func isTechCrunchArticle(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	return host == "techcrunch.com" || host == "www.techcrunch.com" || strings.HasSuffix(host, ".techcrunch.com")
}

func looksLikeFullText(content string) bool {
	if strings.TrimSpace(content) == "" {
		return false
	}
	plain := tagRE.ReplaceAllString(content, " ")
	plain = html.UnescapeString(plain)
	plain = strings.Join(strings.Fields(plain), " ")
	return len([]rune(plain)) >= fullTextCutoff
}
