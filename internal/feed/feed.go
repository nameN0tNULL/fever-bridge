package feed

import (
	"crypto/sha256"
	"encoding/xml"
	"fmt"
	"html"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

type Item struct {
	ID        int64
	FeedID    int64
	Title     string
	Author    string
	URL       string
	GUID      string
	Content   string
	FullTextState string `json:",omitempty"`
	Published time.Time
}

type Parsed struct {
	Title   string
	SiteURL string
	Items   []Item
}

type rssDoc struct {
	Channel struct {
		Title string `xml:"title"`
		Link  string `xml:"link"`
		Items []struct {
			Title       string `xml:"title"`
			Link        string `xml:"link"`
			GUID        string `xml:"guid"`
			Author      string `xml:"author"`
			Creator     string `xml:"creator"`
			PubDate     string `xml:"pubDate"`
			Date        string `xml:"date"`
			Description string `xml:"description"`
			Encoded     string `xml:"encoded"`
		} `xml:"item"`
	} `xml:"channel"`
}

type atomDoc struct {
	Title string `xml:"title"`
	Link  []struct {
		Rel  string `xml:"rel,attr"`
		Href string `xml:"href,attr"`
	} `xml:"link"`
	Entries []struct {
		ID        string `xml:"id"`
		Title     string `xml:"title"`
		Updated   string `xml:"updated"`
		Published string `xml:"published"`
		Author    struct {
			Name string `xml:"name"`
		} `xml:"author"`
		Links []struct {
			Rel  string `xml:"rel,attr"`
			Href string `xml:"href,attr"`
		} `xml:"link"`
		Content struct {
			Body string `xml:",innerxml"`
		} `xml:"content"`
		Summary struct {
			Body string `xml:",innerxml"`
		} `xml:"summary"`
	} `xml:"entry"`
}

func Parse(data []byte, sourceID, sourceURL string) (Parsed, error) {
	feedID := StableFeedID(sourceID)
	var r rssDoc
	if err := xml.Unmarshal(data, &r); err == nil && (r.Channel.Title != "" || len(r.Channel.Items) > 0) {
		out := Parsed{Title: strings.TrimSpace(r.Channel.Title), SiteURL: strings.TrimSpace(r.Channel.Link)}
		for _, x := range r.Channel.Items {
			published := parseDate(first(x.PubDate, x.Date))
			link := resolve(sourceURL, strings.TrimSpace(x.Link))
			guid := first(strings.TrimSpace(x.GUID), link)
			content := first(strings.TrimSpace(x.Encoded), strings.TrimSpace(x.Description))
			out.Items = append(out.Items, Item{ID: StableItemID(published, sourceID, guid), FeedID: feedID, Title: strings.TrimSpace(x.Title), Author: first(strings.TrimSpace(x.Creator), strings.TrimSpace(x.Author)), URL: link, GUID: guid, Content: content, Published: published})
		}
		sortItems(out.Items)
		return out, nil
	}

	var a atomDoc
	if err := xml.Unmarshal(data, &a); err == nil && (a.Title != "" || len(a.Entries) > 0) {
		out := Parsed{Title: strings.TrimSpace(a.Title), SiteURL: atomLink(a.Link)}
		for _, x := range a.Entries {
			published := parseDate(first(x.Published, x.Updated))
			link := resolve(sourceURL, atomLink(x.Links))
			guid := first(strings.TrimSpace(x.ID), link)
			content := first(strings.TrimSpace(x.Content.Body), strings.TrimSpace(x.Summary.Body))
			out.Items = append(out.Items, Item{ID: StableItemID(published, sourceID, guid), FeedID: feedID, Title: strings.TrimSpace(html.UnescapeString(x.Title)), Author: strings.TrimSpace(x.Author.Name), URL: link, GUID: guid, Content: content, Published: published})
		}
		sortItems(out.Items)
		return out, nil
	}
	return Parsed{}, fmt.Errorf("unsupported or invalid RSS/Atom document")
}

func StableFeedID(sourceID string) int64 {
	h := sha256.Sum256([]byte("feed:" + sourceID))
	n := int64(uint32(h[0])<<24 | uint32(h[1])<<16 | uint32(h[2])<<8 | uint32(h[3]))
	n &= 0x7fffffff
	if n == 0 {
		n = 1
	}
	return n
}

func StableGroupID(group string) int64 { return StableFeedID("group:" + group) }

func StableItemID(t time.Time, sourceID, guid string) int64 {
	if t.IsZero() {
		t = time.Unix(1, 0).UTC()
	}
	sec := t.Unix()
	if sec < 1 {
		sec = 1
	}
	h := sha256.Sum256([]byte(sourceID + "\x00" + guid))
	low := int64(uint32(h[0])<<12|uint32(h[1])<<4|uint32(h[2])>>4) & 0xfffff
	id := (sec << 20) | low
	// Keep IDs positive and within JavaScript's safe integer range.
	if id > 9007199254740991 {
		id = 9007199254740991 - (id % 1048576) + low
	}
	return id
}

func parseDate(s string) time.Time {
	s = strings.TrimSpace(s)
	layouts := []string{time.RFC3339, time.RFC3339Nano, time.RFC1123Z, time.RFC1123, time.RFC822Z, time.RFC822, "Mon, 2 Jan 2006 15:04:05 MST", "2006-01-02T15:04:05Z07:00", "2006-01-02"}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC()
		}
	}
	// Deterministic fallback, not time.Now(), to prevent duplicate IDs after restart.
	return time.Unix(1, 0).UTC()
}

func atomLink(links []struct {
	Rel  string `xml:"rel,attr"`
	Href string `xml:"href,attr"`
}) string {
	for _, l := range links {
		if l.Rel == "alternate" || l.Rel == "" {
			return l.Href
		}
	}
	if len(links) > 0 {
		return links[0].Href
	}
	return ""
}

func resolve(base, ref string) string {
	if ref == "" {
		return ""
	}
	r, err := url.Parse(ref)
	if err != nil {
		return ref
	}
	b, err := url.Parse(base)
	if err != nil {
		return ref
	}
	return b.ResolveReference(r).String()
}

func first(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func sortItems(items []Item) {
	sort.Slice(items, func(i, j int) bool {
		if items[i].ID == items[j].ID {
			return items[i].URL < items[j].URL
		}
		return items[i].ID < items[j].ID
	})
}

func IDString(id int64) string { return strconv.FormatInt(id, 10) }
