package zaobaorealtime

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/nameN0tNULL/fever-bridge/internal/config"
	"github.com/nameN0tNULL/fever-bridge/internal/feed"
	"github.com/nameN0tNULL/fever-bridge/internal/fulltext"
	"github.com/nameN0tNULL/fever-bridge/internal/sourceplugins"
)

const defaultBase = "https://www.zaobao.com.sg"

var (
	anchorRE = regexp.MustCompile(`(?is)<a\b([^>]*)>(.*?)</a>`)
	hrefRE = regexp.MustCompile(`(?is)\bhref\s*=\s*["']([^"']+)["']`)
	tagRE = regexp.MustCompile(`(?is)<[^>]+>`)
	storyDateRE = regexp.MustCompile(`(?i)/story(\d{8})-`)
	scriptRE = regexp.MustCompile(`(?is)<script\b([^>]*)>(.*?)</script>`)
	classElementRE = regexp.MustCompile(`(?is)<([a-zA-Z][a-zA-Z0-9]*)\b[^>]*\bclass\s*=\s*["'][^"']*(?:articleBody|article-body)[^"']*["'][^>]*>`)
)

type plugin struct{}

type candidate struct {
	title string
	link string
	published time.Time
}

type result struct {
	index int
	item feed.Item
}

func (plugin) ID() string { return "zaobao-realtime" }

func init() { sourceplugins.Register(plugin{}) }

func (plugin) Load(ctx context.Context, src config.Source, fetcher sourceplugins.Fetcher) (feed.Parsed, error) {
	section := sectionFromSource(src.URL)
	listURL := defaultBase + "/realtime/" + url.PathEscape(section) + "/"
	data, finalURL, err := fetcher.Get(ctx, listURL)
	if err != nil {
		return feed.Parsed{}, fmt.Errorf("Zaobao realtime list: %w", err)
	}
	candidates := parseCandidates(data, finalURL, section)
	if len(candidates) == 0 {
		return feed.Parsed{}, fmt.Errorf("Zaobao realtime list contained no article links")
	}
	if len(candidates) > 30 {
		candidates = candidates[:30]
	}

	items := make([]feed.Item, len(candidates))
	if src.FullText {
		items = loadArticles(ctx, src.ID, candidates, fetcher)
	} else {
		for i, c := range candidates {
			items[i] = makeItem(src.ID, c, metadataHTML(c.title, c.link), c.published)
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Published.Equal(items[j].Published) {
			return items[i].URL < items[j].URL
		}
		return items[i].Published.Before(items[j].Published)
	})
	return feed.Parsed{Title: src.Title, SiteURL: listURL, Items: items}, nil
}

func sectionFromSource(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "china"
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	for i := 0; i+2 < len(parts); i++ {
		if parts[i] == "zaobao" && parts[i+1] == "realtime" && parts[i+2] != "" {
			return safeSection(parts[i+2])
		}
	}
	for i := 0; i+1 < len(parts); i++ {
		if parts[i] == "realtime" && parts[i+1] != "" {
			return safeSection(parts[i+1])
		}
	}
	return "china"
}

func safeSection(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	switch s {
	case "china", "singapore", "world", "finance", "zfinance":
		if s == "zfinance" {
			return "finance"
		}
		return s
	default:
		return "china"
	}
}

func parseCandidates(data []byte, base, section string) []candidate {
	seen := map[string]bool{}
	out := []candidate{}
	for _, m := range anchorRE.FindAllSubmatch(data, -1) {
		hrefMatch := hrefRE.FindSubmatch(m[1])
		if len(hrefMatch) != 2 {
			continue
		}
		ref, err := url.Parse(html.UnescapeString(strings.TrimSpace(string(hrefMatch[1]))))
		if err != nil {
			continue
		}
		b, err := url.Parse(base)
		if err != nil {
			continue
		}
		link := b.ResolveReference(ref).String()
		u, err := url.Parse(link)
		if err != nil || !isZaobaoHost(u.Hostname()) || !isSectionStory(u.Path, section) || seen[link] {
			continue
		}
		title := cleanText(string(m[2]))
		if title == "" {
			continue
		}
		seen[link] = true
		out = append(out, candidate{title: title, link: link, published: dateFromStoryURL(u.Path)})
	}
	return out
}

func isZaobaoHost(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	return host == "zaobao.com" || host == "www.zaobao.com" || host == "zaobao.com.sg" || host == "www.zaobao.com.sg"
}

func isSectionStory(path, section string) bool {
	p := strings.ToLower(path)
	return strings.Contains(p, "/realtime/"+section+"/story") || (section == "china" && strings.Contains(p, "/news/china/story"))
}

func cleanText(s string) string {
	s = tagRE.ReplaceAllString(s, " ")
	s = html.UnescapeString(s)
	return strings.Join(strings.Fields(s), " ")
}

func dateFromStoryURL(path string) time.Time {
	m := storyDateRE.FindStringSubmatch(path)
	if len(m) != 2 {
		return time.Time{}
	}
	loc, _ := time.LoadLocation("Asia/Singapore")
	t, err := time.ParseInLocation("20060102", m[1], loc)
	if err != nil {
		return time.Time{}
	}
	return t.UTC()
}

func loadArticles(ctx context.Context, sourceID string, candidates []candidate, fetcher sourceplugins.Fetcher) []feed.Item {
	out := make([]feed.Item, len(candidates))
	jobs := make(chan int)
	results := make(chan result, len(candidates))
	workers := 6
	if len(candidates) < workers {
		workers = len(candidates)
	}
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				c := candidates[i]
				item := makeItem(sourceID, c, metadataHTML(c.title, c.link), c.published)
				item.FullTextState="failed"
				if data, finalURL, err := fetcher.Get(ctx, c.link); err == nil {
					title, published := articleMetadata(data)
					if title != "" {
						item.Title = title
					}
					if !published.IsZero() {
						item.Published = published
					}
					if fragment := extractArticleBody(data); fragment != "" {
						if body := strings.TrimSpace(fulltext.Extract([]byte(fragment), finalURL)); body != "" {
							item.Content = body
							item.FullTextState="ready"
						}
					}
					item.URL = finalURL
					item.GUID = finalURL
					item.ID = feed.StableItemID(item.Published, sourceID, item.GUID)
				}
				results <- result{index: i, item: item}
			}
		}()
	}
	go func() {
		for i := range candidates {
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

func makeItem(sourceID string, c candidate, content string, published time.Time) feed.Item {
	return feed.Item{
		ID: feed.StableItemID(published, sourceID, c.link), FeedID: feed.StableFeedID(sourceID),
		Title: c.title, URL: c.link, GUID: c.link, Content: content, Published: published,
	}
}

func metadataHTML(title, link string) string {
	return `<p>` + html.EscapeString(title) + `</p><p><a href="` + html.EscapeString(link) + `">在联合早报阅读 →</a></p>`
}

func articleMetadata(data []byte) (string, time.Time) {
	for _, m := range scriptRE.FindAllSubmatch(data, -1) {
		attrs := strings.ToLower(string(m[1]))
		if !strings.Contains(attrs, "application/ld+json") {
			continue
		}
		var value any
		cleaned := strings.Map(func(r rune) rune {
			if r < 0x20 && r != '\n' && r != '\r' && r != '\t' {
				return -1
			}
			return r
		}, string(m[2]))
		if json.Unmarshal([]byte(cleaned), &value) != nil {
			continue
		}
		if obj := findNewsArticle(value); obj != nil {
			title, _ := obj["headline"].(string)
			date, _ := obj["datePublished"].(string)
			return strings.TrimSpace(title), parsePublished(date)
		}
	}
	return "", time.Time{}
}

func findNewsArticle(v any) map[string]any {
	switch x := v.(type) {
	case map[string]any:
		if isNewsArticleType(x["@type"]) {
			return x
		}
		for _, child := range x {
			if found := findNewsArticle(child); found != nil {
				return found
			}
		}
	case []any:
		for _, child := range x {
			if found := findNewsArticle(child); found != nil {
				return found
			}
		}
	}
	return nil
}

func isNewsArticleType(v any) bool {
	switch x := v.(type) {
	case string:
		return strings.EqualFold(x, "NewsArticle")
	case []any:
		for _, item := range x {
			if s, ok := item.(string); ok && strings.EqualFold(s, "NewsArticle") {
				return true
			}
		}
	}
	return false
}

func parsePublished(s string) time.Time {
	for _, layout := range []string{time.RFC3339, time.RFC3339Nano, "2006-01-02T15:04:05Z07:00"} {
		if t, err := time.Parse(layout, strings.TrimSpace(s)); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}

func extractArticleBody(data []byte) string {
	m := classElementRE.FindSubmatchIndex(data)
	if m == nil || len(m) < 4 {
		return ""
	}
	tag := strings.ToLower(string(data[m[2]:m[3]]))
	start := m[1]
	re := regexp.MustCompile(`(?is)</?` + regexp.QuoteMeta(tag) + `\b[^>]*>`)
	depth := 1
	for _, hit := range re.FindAllIndex(data[start:], -1) {
		raw := strings.TrimSpace(strings.ToLower(string(data[start+hit[0] : start+hit[1]])))
		if strings.HasPrefix(raw, "</") {
			depth--
			if depth == 0 {
				return string(data[m[0] : start+hit[1]])
			}
		} else if !strings.HasSuffix(raw, "/>") {
			depth++
		}
	}
	return ""
}
