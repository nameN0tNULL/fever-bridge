package admin

import (
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"unicode"

	"github.com/nameN0tNULL/fever-bridge/internal/feed"
	"github.com/nameN0tNULL/fever-bridge/internal/fulltext"
)

const fulltextPreviewLimit = 12

type fulltextCandidate struct {
	Title     string `json:"title"`
	URL       string `json:"url"`
	Published string `json:"published,omitempty"`
}

func (h *Handler) fulltextCandidates(w http.ResponseWriter, r *http.Request, rawURL string) {
	if err := validatePreviewURL(rawURL); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	data, finalURL, err := h.fetch.Get(r.Context(), rawURL)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	parsed, err := feed.Parse(data, "admin-fulltext-preview", finalURL)
	if err != nil {
		discovered := discoverFeed(data, finalURL)
		if discovered == "" {
			http.Error(w, "URL is not a supported RSS/Atom feed and no feed was discovered", http.StatusUnprocessableEntity)
			return
		}
		data, finalURL, err = h.fetch.Get(r.Context(), discovered)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		parsed, err = feed.Parse(data, "admin-fulltext-preview", finalURL)
		if err != nil {
			http.Error(w, "discovered URL is not a supported RSS/Atom feed: "+err.Error(), http.StatusUnprocessableEntity)
			return
		}
	}

	candidates := previewCandidates(parsed.Items, fulltextPreviewLimit)
	if len(candidates) == 0 {
		http.Error(w, "feed contains no article URLs that can be previewed", http.StatusUnprocessableEntity)
		return
	}
	jsonResponse(w, map[string]any{
		"ok":         true,
		"feed_url":   finalURL,
		"feed_title": parsed.Title,
		"items":      candidates,
	})
}

func (h *Handler) fulltextPreview(w http.ResponseWriter, r *http.Request, rawURL, pluginID, selector string) {
	if err := validatePreviewURL(rawURL); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	pluginID = strings.TrimSpace(pluginID)
	if pluginID == "" {
		pluginID = fulltext.DefaultPluginID()
	}
	if _, ok := fulltext.Get(pluginID); !ok {
		http.Error(w, fmt.Sprintf("unknown full-text plugin %q", pluginID), http.StatusBadRequest)
		return
	}

	data, finalURL, err := h.fetch.Get(r.Context(), rawURL)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	body, err := fulltext.ExtractWith(pluginID, data, finalURL, strings.TrimSpace(selector))
	if err != nil {
		http.Error(w, "full-text extraction failed: "+err.Error(), http.StatusUnprocessableEntity)
		return
	}
	body = strings.TrimSpace(body)
	if body == "" {
		http.Error(w, "full-text extraction returned an empty body", http.StatusUnprocessableEntity)
		return
	}

	jsonResponse(w, map[string]any{
		"ok":         true,
		"url":        finalURL,
		"plugin":     pluginID,
		"selector":   strings.TrimSpace(selector),
		"text_chars": previewTextChars(body),
		"html_bytes": len([]byte(body)),
		"html":       body,
	})
}

func validatePreviewURL(rawURL string) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return fmt.Errorf("url must be an absolute http/https URL")
	}
	return nil
}

func previewCandidates(items []feed.Item, limit int) []fulltextCandidate {
	if limit <= 0 {
		return nil
	}
	ordered := append([]feed.Item(nil), items...)
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].Published.Equal(ordered[j].Published) {
			return ordered[i].ID > ordered[j].ID
		}
		return ordered[i].Published.After(ordered[j].Published)
	})
	seen := map[string]bool{}
	out := make([]fulltextCandidate, 0, min(limit, len(ordered)))
	for _, item := range ordered {
		articleURL := strings.TrimSpace(item.URL)
		if articleURL == "" || seen[articleURL] {
			continue
		}
		seen[articleURL] = true
		candidate := fulltextCandidate{Title: strings.TrimSpace(item.Title), URL: articleURL}
		if !item.Published.IsZero() {
			candidate.Published = item.Published.UTC().Format("2006-01-02T15:04:05Z07:00")
		}
		out = append(out, candidate)
		if len(out) >= limit {
			break
		}
	}
	return out
}

var previewTagRE = regexp.MustCompile(`(?s)<[^>]+>`)

func previewTextChars(body string) int {
	text := html.UnescapeString(previewTagRE.ReplaceAllString(body, " "))
	count := 0
	for _, r := range text {
		if !unicode.IsSpace(r) {
			count++
		}
	}
	return count
}
