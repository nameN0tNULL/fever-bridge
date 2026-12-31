package app

import (
	"context"
	"crypto/md5"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nameN0tNULL/fever-bridge/internal/catalog"
	"github.com/nameN0tNULL/fever-bridge/internal/config"
	"github.com/nameN0tNULL/fever-bridge/internal/database"
	"github.com/nameN0tNULL/fever-bridge/internal/feed"
	"github.com/nameN0tNULL/fever-bridge/internal/fetch"
	"github.com/nameN0tNULL/fever-bridge/internal/fulltext"
	"github.com/nameN0tNULL/fever-bridge/internal/sourceplugins"
	_ "github.com/nameN0tNULL/fever-bridge/internal/sourceplugins/reuterschina"
	"github.com/nameN0tNULL/fever-bridge/internal/translation"
)

//go:embed web/*
var webFS embed.FS

type cached struct {
	data     []byte
	finalURL string
	expires  time.Time
}

type Server struct {
	catalog                                              *catalog.Catalog
	db                                                   *database.Store
	fetch                                                *fetch.Client
	translator                                           translation.Translator
	gemini                                               *translation.Gemini
	jobs                                                 *sourceJobs
	adminUser, adminPass, feverUser, feverPass, rssToken string
	credentials *database.Credentials
	cacheMu                                              sync.Mutex
	cache                                                map[string]cached
}

func New(cat *catalog.Catalog, db *database.Store) (*Server, error) {
	return newServer(cat, db, nil)
}

func NewWithCredentials(cat *catalog.Catalog, db *database.Store, credentials *database.Credentials) (*Server, error) {
	if credentials == nil {
		return nil, fmt.Errorf("credentials are required")
	}
	return newServer(cat, db, credentials)
}

func newServer(cat *catalog.Catalog, db *database.Store, credentials *database.Credentials) (*Server, error) {
	if cat == nil {
		return nil, fmt.Errorf("source catalog is required")
	}
	s := &Server{
		credentials: credentials,
		catalog:    cat,
		db:         db,
		fetch:      fetch.New(),
		translator: translation.FromEnv(),
		gemini:     translation.GeminiFromEnv(),
		jobs:       newSourceJobs(),
		adminUser:  env("ADMIN_USERNAME", "admin"),
		adminPass:  os.Getenv("ADMIN_PASSWORD"),
		feverUser:  env("FEVER_USERNAME", "rss"),
		feverPass:  os.Getenv("FEVER_PASSWORD"),
		rssToken:   os.Getenv("RSS_TOKEN"),
		cache:      map[string]cached{},
	}
	if credentials == nil && (s.adminPass == "" || s.feverPass == "" || len(s.rssToken) < 24) {
		return nil, fmt.Errorf("ADMIN_PASSWORD and FEVER_PASSWORD are required; RSS_TOKEN must be at least 24 characters")
	}
	return s, nil
}

func env(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		io.WriteString(w, "ok\n")
	})
	mux.Handle("/admin/", s.adminAuth(http.HandlerFunc(s.admin)))
	mux.HandleFunc("/fever/", s.fever)
	mux.HandleFunc("/rss/", s.rss)
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) { http.NotFound(w, nil) })
	return securityHeaders(mux)
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'")
		next.ServeHTTP(w, r)
	})
}

func (s *Server) adminAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, p, ok := r.BasicAuth()
		if !ok || !s.validAdmin(u, p) {
			w.Header().Set("WWW-Authenticate", `Basic realm="FeverBridge Admin"`)
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func secureEq(a, b string) bool {
	ah := sha256.Sum256([]byte(a))
	bh := sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(ah[:], bh[:]) == 1
}

func (s *Server) admin(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/admin/" {
		b, _ := webFS.ReadFile("web/admin.html")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(b)
		return
	}
	if r.URL.Path == "/admin/api/sources" {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(s.catalog.Config().Sources)
		return
	}
	if r.URL.Path == "/admin/api/probe" && r.Method == http.MethodPost {
		var req struct {
			URL string `json:"url"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
			http.Error(w, "bad JSON", 400)
			return
		}
		data, finalURL, err := s.cachedGet(r.Context(), req.URL)
		if err != nil {
			http.Error(w, err.Error(), 502)
			return
		}
		result := map[string]any{"final_url": finalURL, "bytes": len(data), "looks_like_feed": strings.Contains(strings.ToLower(string(data[:min(len(data), 2048)])), "<rss") || strings.Contains(strings.ToLower(string(data[:min(len(data), 2048)])), "<feed")}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(result)
		return
	}
	http.NotFound(w, r)
}

func (s *Server) fever(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad request", 400)
		return
	}
	auth := s.validFever(r.Form.Get("api_key"))
	out := map[string]any{"api_version": 3, "auth": boolInt(auth), "last_refreshed_on_time": time.Now().Unix()}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if !auth {
		json.NewEncoder(w).Encode(out)
		return
	}

	stateResponse, markErr := s.applyFeverMark(r.Context(), r.Form)
	if markErr != nil {
		out["error"] = feverStateError("write", markErr).Error()
	}

	if _, ok := r.URL.Query()["groups"]; ok {
		groups, feedsGroups := s.groups()
		out["groups"] = groups
		out["feeds_groups"] = feedsGroups
	}
	if _, ok := r.URL.Query()["feeds"]; ok {
		out["feeds"] = s.feverFeeds()
	}
	if _, ok := r.URL.Query()["items"]; ok {
		items, err := s.feverItems(r.Context(), r.URL.Query())
		if err != nil {
			out["error"] = err.Error()
		} else {
			out["items"] = items
			out["total_items"] = len(items)
		}
	}
	if _, ok := r.URL.Query()["unread_item_ids"]; ok || stateResponse == "unread" {
		ids, err := s.feverUnreadItemIDs(r.Context())
		if err != nil {
			out["error"] = feverStateError("unread", err).Error()
		} else {
			out["unread_item_ids"] = ids
		}
	}
	if _, ok := r.URL.Query()["saved_item_ids"]; ok || stateResponse == "saved" {
		ids, err := s.feverSavedItemIDs(r.Context())
		if err != nil {
			out["error"] = feverStateError("saved", err).Error()
		} else {
			out["saved_item_ids"] = ids
		}
	}
	json.NewEncoder(w).Encode(out)
}

func (s *Server) validAdmin(user, pass string) bool {
	if s.credentials != nil { return s.credentials.ValidAdmin(user, pass) }
	return secureEq(user, s.adminUser) && secureEq(pass, s.adminPass)
}

func (s *Server) validRSS(token string) bool {
	if s.credentials != nil { return s.credentials.ValidRSS(token) }
	return secureEq(token, s.rssToken)
}

func (s *Server) validFever(got string) bool {
	if s.credentials != nil { return s.credentials.ValidFever(got) }
	sum := md5.Sum([]byte(s.feverUser + ":" + s.feverPass))
	expected := hex.EncodeToString(sum[:])
	return secureEq(got, expected)
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func (s *Server) feverFeeds() []map[string]any {
	cfg := s.catalog.Config()
	out := make([]map[string]any, 0, len(cfg.Sources))
	for _, src := range cfg.Sources {
		out = append(out, map[string]any{"id": feed.StableFeedID(src.ID), "favicon_id": 0, "title": src.Title, "url": src.URL, "site_url": src.URL, "is_spark": 0, "last_updated_on_time": time.Now().Unix()})
	}
	return out
}

func (s *Server) groups() ([]map[string]any, []map[string]any) {
	cfg := s.catalog.Config()
	m := map[string][]string{}
	for _, src := range cfg.Sources {
		id := strconv.FormatInt(feed.StableFeedID(src.ID), 10)
		m[src.Group] = append(m[src.Group], id)
	}
	names := make([]string, 0, len(m))
	for k := range m {
		names = append(names, k)
	}
	sort.Strings(names)
	g := []map[string]any{}
	fg := []map[string]any{}
	for _, name := range names {
		gid := feed.StableGroupID(name)
		g = append(g, map[string]any{"id": gid, "title": name})
		fg = append(fg, map[string]any{"group_id": gid, "feed_ids": strings.Join(m[name], ",")})
	}
	return g, fg
}

func (s *Server) feverItems(ctx context.Context, q url.Values) ([]map[string]any, error) {
	all, err := s.loadItems(ctx)
	if err != nil {
		return nil, err
	}
	filtered := filterFeverItems(all, q)

	states := map[int64]database.ItemState{}
	if s.db != nil && s.db.Enabled() && len(filtered) > 0 {
		ids := make([]int64, 0, len(filtered))
		for _, it := range filtered {
			ids = append(ids, it.ID)
		}
		states, err = s.db.ItemStates(ctx, ids)
		if err != nil {
			return nil, err
		}
	}

	out := make([]map[string]any, 0, len(filtered))
	for _, it := range filtered {
		content := it.Content
		src := s.sourceByFeedID(it.FeedID)
		if src != nil && !src.Bilingual && !src.FullText {
			content = s.prepareContent(ctx, *src, it, content)
		}
		st := states[it.ID]
		out = append(out, map[string]any{
			"id": it.ID, "feed_id": it.FeedID, "title": it.Title, "author": it.Author,
			"html": content, "url": it.URL, "is_saved": boolInt(st.IsSaved),
			"is_read": boolInt(st.IsRead), "created_on_time": it.Published.Unix(),
		})
	}
	return out, nil
}

func (s *Server) loadSource(ctx context.Context, src config.Source) (feed.Parsed, error) {
	if src.Plugin != "" {
		return sourceplugins.Load(ctx, src, s.fetch)
	}
	data, finalURL, err := s.cachedGet(ctx, src.URL)
	if err != nil {
		return feed.Parsed{}, err
	}
	return feed.Parse(data, src.ID, finalURL)
}

func (s *Server) loadItems(ctx context.Context) ([]feed.Item, error) {
	cfg := s.catalog.Config()
	var all []feed.Item
	var firstErr error
	for _, src := range cfg.Sources {
		var p feed.Parsed
		var err error
		if src.Bilingual || src.FullText {
			view := s.processedSource(ctx, src)
			if !view.Ready {
				// The Fever protocol has no processing state. Keep other feeds
				// available and publish this source once its background job is ready.
				continue
			}
			p = view.Parsed
		} else {
			p, err = s.loadSource(ctx, src)
		}
		if err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("%s: %w", src.ID, err)
			}
			continue
		}
		if s.db != nil && s.db.Enabled() {
			if err := s.db.RememberFeedItems(ctx, src, p); err != nil {
				if firstErr == nil {
					firstErr = fmt.Errorf("%s Fever state persistence: %w", src.ID, err)
				}
				continue
			}
		}
		all = append(all, p.Items...)
	}
	sort.Slice(all, func(i, j int) bool { return all[i].ID < all[j].ID })
	if len(all) == 0 && firstErr != nil {
		return nil, firstErr
	}
	return all, nil
}

func (s *Server) prepareContent(ctx context.Context, src config.Source, it feed.Item, content string) string {
	// Plugin sources are expected to return content from their authorized source.
	// Never use the public article URL as an implicit full-text fallback for plugins.
	if src.FullText && src.Plugin == "" && it.URL != "" {
		if data, finalURL, err := s.cachedGet(ctx, it.URL); err == nil {
			content = fulltext.Extract(data, finalURL)
		}
	}
	return content
}

func (s *Server) sourceByFeedID(id int64) *config.Source {
	cfg := s.catalog.Config()
	for i := range cfg.Sources {
		if feed.StableFeedID(cfg.Sources[i].ID) == id {
			src := cfg.Sources[i]
			return &src
		}
	}
	return nil
}

func (s *Server) rss(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(parts) != 3 || parts[0] != "rss" || !s.validRSS(parts[1]) {
		http.NotFound(w, r)
		return
	}
	sourceID := strings.TrimSuffix(parts[2], ".xml")
	cfg := s.catalog.Config()
	var src *config.Source
	for i := range cfg.Sources {
		if cfg.Sources[i].ID == sourceID {
			copy := cfg.Sources[i]
			src = &copy
			break
		}
	}
	if src == nil {
		http.NotFound(w, r)
		return
	}

	var parsed feed.Parsed
	var err error
	processed := false
	if src.Bilingual || src.FullText {
		view := s.processedSource(r.Context(), *src)
		if !view.Ready {
			s.writeProcessingRSS(w, *src, view)
			return
		}
		parsed = view.Parsed
		processed = true
	} else {
		parsed, err = s.loadSource(r.Context(), *src)
		if err != nil {
			http.Error(w, "upstream unavailable: "+err.Error(), 502)
			return
		}
	}

	type Item struct {
		XMLName     xml.Name `xml:"item"`
		Title       string   `xml:"title"`
		Link        string   `xml:"link"`
		GUID        string   `xml:"guid"`
		PubDate     string   `xml:"pubDate"`
		Description string   `xml:"description"`
	}
	type Channel struct {
		XMLName     xml.Name `xml:"channel"`
		Title       string   `xml:"title"`
		Link        string   `xml:"link"`
		Description string   `xml:"description"`
		Items       []Item   `xml:"item"`
	}
	type RSS struct {
		XMLName xml.Name `xml:"rss"`
		Version string   `xml:"version,attr"`
		Channel Channel  `xml:"channel"`
	}
	rr := RSS{Version: "2.0", Channel: Channel{Title: src.Title, Link: parsed.SiteURL, Description: "Full-text feed generated by FeverBridge"}}
	for _, it := range parsed.Items {
		content := it.Content
		if !processed {
			content = s.prepareContent(r.Context(), *src, it, content)
		}
		rr.Channel.Items = append(rr.Channel.Items, Item{Title: it.Title, Link: it.URL, GUID: it.GUID, PubDate: it.Published.Format(time.RFC1123Z), Description: content})
	}
	w.Header().Set("Content-Type", "application/rss+xml; charset=utf-8")
	w.Write([]byte(xml.Header))
	xml.NewEncoder(w).Encode(rr)
}

func (s *Server) cachedGet(ctx context.Context, u string) ([]byte, string, error) {
	now := time.Now()
	s.cacheMu.Lock()
	if c, ok := s.cache[u]; ok && now.Before(c.expires) {
		data := append([]byte(nil), c.data...)
		final := c.finalURL
		s.cacheMu.Unlock()
		return data, final, nil
	}
	s.cacheMu.Unlock()
	data, final, err := s.fetch.Get(ctx, u)
	if err != nil {
		return nil, "", err
	}
	s.cacheMu.Lock()
	if len(s.cache) > 128 {
		for k, c := range s.cache {
			if now.After(c.expires) {
				delete(s.cache, k)
			}
		}
	}
	s.cache[u] = cached{data: append([]byte(nil), data...), finalURL: final, expires: now.Add(5 * time.Minute)}
	s.cacheMu.Unlock()
	return data, final, nil
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func LogStartup(addr string, cfg config.Config) {
	log.Printf("FeverBridge listening on %s with %d source(s)", addr, len(cfg.Sources))
}
