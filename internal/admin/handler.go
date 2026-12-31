package admin

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"time"
	"strings"

	"github.com/nameN0tNULL/fever-bridge/internal/catalog"
	"github.com/nameN0tNULL/fever-bridge/internal/config"
	"github.com/nameN0tNULL/fever-bridge/internal/fetch"
	"github.com/nameN0tNULL/fever-bridge/internal/fulltext"
	"github.com/nameN0tNULL/fever-bridge/internal/sourceplugins"
)

type Handler struct {
	next      http.Handler
	catalog   *catalog.Catalog
	fetch     *fetch.Client
	adminUser string
	adminPass string
	verify func(string, string) bool
	limit *authLimiter
}

func New(next http.Handler, cat *catalog.Catalog, user, pass string) http.Handler {
	return &Handler{next: next, catalog: cat, fetch: fetch.New(), adminUser: user, adminPass: pass, limit: newAuthLimiter()}
}

func NewWithVerifier(next http.Handler, cat *catalog.Catalog, verify func(string, string) bool) http.Handler {
	return &Handler{next: next, catalog: cat, fetch: fetch.New(), verify: verify, limit: newAuthLimiter()}
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !strings.HasPrefix(r.URL.Path, "/admin/") {
		h.next.ServeHTTP(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if _, _, ok := r.BasicAuth(); !ok {
		// The initial browser challenge is not a failed password attempt.
		h.unauthorized(w)
		return
	}
	peer := authPeer(r)
	if retry := h.limit.retry(peer); retry > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(retry))
		http.Error(w, "Too many sign-in attempts. Try again later.", http.StatusTooManyRequests)
		return
	}
	select {
	case h.limit.slots <- struct{}{}:
	default:
		w.Header().Set("Retry-After", "1")
		http.Error(w, "Sign-in busy. Try again shortly.", http.StatusTooManyRequests)
		return
	}
	authorized := h.authorized(r)
	h.limit.record(peer, authorized)
	<-h.limit.slots
	if !authorized {
		h.unauthorized(w)
		return
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'; form-action 'self'")

	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/admin/":
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(w, pageHTML)
	case r.Method == http.MethodGet && r.URL.Path == "/admin/app.js":
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
		io.WriteString(w, appJS)
	case r.Method == http.MethodGet && r.URL.Path == "/admin/api/status":
		h.runtimeStatus(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/admin/api/sources":
		h.listSources(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/admin/api/plugins":
		jsonResponse(w, map[string]any{
			"plugins":                 sourceplugins.IDs(),
			"fulltext_plugins":        fulltext.IDs(),
			"default_fulltext_plugin": fulltext.DefaultPluginID(),
			"translation_configured": strings.TrimSpace(os.Getenv("GEMINI_API_KEY")) != "" ||
				strings.TrimSpace(os.Getenv("TRANSLATION_WEBHOOK_URL")) != "" ||
				strings.TrimSpace(os.Getenv("AZURE_TRANSLATOR_KEY")) != "",
		})
	case r.Method == http.MethodPost && r.URL.Path == "/admin/api/probe":
		h.requireJSON(w, r, h.probe)
	case r.Method == http.MethodPost && r.URL.Path == "/admin/api/sources":
		h.requireJSON(w, r, h.createSource)
	case strings.HasPrefix(r.URL.Path, "/admin/api/sources/") && r.Method == http.MethodPut:
		h.requireJSON(w, r, h.updateSource)
	case strings.HasPrefix(r.URL.Path, "/admin/api/sources/") && r.Method == http.MethodDelete:
		h.deleteSource(w, r)
	default:
		http.NotFound(w, r)
	}
}

func (h *Handler) unauthorized(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", `Basic realm="FeverBridge Admin"`)
	http.Error(w, "Unauthorized", http.StatusUnauthorized)
}

func (h *Handler) runtimeStatus(w http.ResponseWriter, r *http.Request) {
	status := map[string]any{"status": "ok", "persistence": "memory", "database_ok": false}
	if h.catalog != nil {
		status["persistence"] = h.catalog.Backend()
		if db := h.catalog.Database(); db != nil && db.Enabled() {
			ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
			defer cancel()
			stats, err := db.Stats(ctx)
			if err != nil {
				status["status"] = "degraded"
			} else {
				status["database_ok"] = true
				status["database"] = stats
			}
		}
	}
	jsonResponse(w, status)
}

func (h *Handler) authorized(r *http.Request) bool {
	u, p, ok := r.BasicAuth()
	if h.verify != nil { return ok && h.verify(u, p) }
	return ok && secureEq(u, h.adminUser) && secureEq(p, h.adminPass)
}

func secureEq(a, b string) bool {
	ah := sha256.Sum256([]byte(a))
	bh := sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(ah[:], bh[:]) == 1
}

func (h *Handler) requireJSON(w http.ResponseWriter, r *http.Request, fn func(http.ResponseWriter, *http.Request)) {
	if !strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "application/json") {
		http.Error(w, "application/json required", http.StatusUnsupportedMediaType)
		return
	}
	fn(w, r)
}

func (h *Handler) loadConfig(context.Context) (config.Config, error) {
	if h.catalog == nil {
		return config.Config{}, fmt.Errorf("source catalog is not configured")
	}
	return h.catalog.Config(), nil
}

func (h *Handler) saveConfig(ctx context.Context, cfg config.Config, message string) error {
	if h.catalog == nil {
		return fmt.Errorf("source catalog is not configured")
	}
	return h.catalog.Save(ctx, cfg, message)
}

func (h *Handler) listSources(w http.ResponseWriter, r *http.Request) {
	cfg, err := h.loadConfig(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	states := map[string]any{}
	progress:=map[string]any{}
	if h.catalog != nil {
		if db := h.catalog.Database(); db != nil && db.Enabled() {
			if got,err:=db.ListRefreshProgress(r.Context());err==nil{for k,v:=range got{progress[k]=v}}
			if got, err := db.ListSourceStates(r.Context()); err == nil {
				for k, v := range got {
					states[k] = v
				}
			}
		}
	}
	backend := "memory"
	writable := false
	if h.catalog != nil {
		backend = h.catalog.Backend()
		writable = h.catalog.Writable()
	}
	jsonResponse(w, map[string]any{"sources": cfg.Sources, "states": states, "progress":progress, "writable": writable, "backend": backend})
}

func (h *Handler) createSource(w http.ResponseWriter, r *http.Request) {
	var src config.Source
	if err := decodeJSON(r, &src); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	if err := validateSource(src); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	cfg, err := h.loadConfig(r.Context())
	if err != nil {
		http.Error(w, err.Error(), 502)
		return
	}
	for _, existing := range cfg.Sources {
		if existing.ID == src.ID {
			http.Error(w, "source id already exists", 409)
			return
		}
	}
	cfg.Sources = append(cfg.Sources, src)
	sort.Slice(cfg.Sources, func(i, j int) bool { return cfg.Sources[i].ID < cfg.Sources[j].ID })
	if err := h.saveConfig(r.Context(), cfg, "config: add source "+src.ID); err != nil {
		http.Error(w, err.Error(), 502)
		return
	}
	jsonResponse(w, map[string]any{"ok": true, "source": src, "backend": h.catalog.Backend(), "redeploying": false})
}

func (h *Handler) updateSource(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/admin/api/sources/")
	var src config.Source
	if err := decodeJSON(r, &src); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	if src.ID == "" {
		src.ID = id
	}
	if src.ID != id {
		http.Error(w, "source id cannot be changed; delete and recreate it", 400)
		return
	}
	if err := validateSource(src); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	cfg, err := h.loadConfig(r.Context())
	if err != nil {
		http.Error(w, err.Error(), 502)
		return
	}
	found := false
	for i := range cfg.Sources {
		if cfg.Sources[i].ID == id {
			cfg.Sources[i] = src
			found = true
			break
		}
	}
	if !found {
		http.NotFound(w, r)
		return
	}
	if err := h.saveConfig(r.Context(), cfg, "config: update source "+id); err != nil {
		http.Error(w, err.Error(), 502)
		return
	}
	jsonResponse(w, map[string]any{"ok": true, "source": src, "backend": h.catalog.Backend(), "redeploying": false})
}

func (h *Handler) deleteSource(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/admin/api/sources/")
	cfg, err := h.loadConfig(r.Context())
	if err != nil {
		http.Error(w, err.Error(), 502)
		return
	}
	out := cfg.Sources[:0]
	found := false
	for _, src := range cfg.Sources {
		if src.ID == id {
			found = true
			continue
		}
		out = append(out, src)
	}
	if !found {
		http.NotFound(w, r)
		return
	}
	cfg.Sources = out
	if err := h.saveConfig(r.Context(), cfg, "config: delete source "+id); err != nil {
		http.Error(w, err.Error(), 502)
		return
	}
	jsonResponse(w, map[string]any{"ok": true, "backend": h.catalog.Backend(), "redeploying": false})
}

func validateSource(src config.Source) error {
	if ok, _ := regexp.MatchString(`^[a-z0-9][a-z0-9_-]{0,63}$`, src.ID); !ok {
		return fmt.Errorf("id must match [a-z0-9][a-z0-9_-]{0,63}")
	}
	if strings.TrimSpace(src.Title) == "" {
		return fmt.Errorf("title is required")
	}
	u, err := url.Parse(src.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("url must be an absolute http/https URL")
	}
	if src.Plugin != "" {
		if _, ok := sourceplugins.Get(src.Plugin); !ok {
			return fmt.Errorf("unknown plugin %q", src.Plugin)
		}
	}
	if src.FullTextPlugin != "" {
		if !src.FullText {
			return fmt.Errorf("full-text plugin requires full_text=true")
		}
		if src.Plugin != "" {
			return fmt.Errorf("full-text plugin is only supported for generic RSS/Atom sources")
		}
		if _, ok := fulltext.Get(src.FullTextPlugin); !ok {
			return fmt.Errorf("unknown full-text plugin %q", src.FullTextPlugin)
		}
	}
	return nil
}

func decodeJSON(r *http.Request, dst any) error {
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("bad JSON: %w", err)
	}
	return nil
}

func (h *Handler) probe(w http.ResponseWriter, r *http.Request) {
	var req struct{ URL string `json:"url"` }
	if err := decodeJSON(r, &req); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	u, err := url.Parse(req.URL)
	if err != nil || u.Host == "" {
		http.Error(w, "invalid URL", 400)
		return
	}
	host := strings.ToLower(strings.TrimPrefix(u.Hostname(), "www."))
	if host == "reuters.com" && strings.HasPrefix(u.Path, "/world/china") {
		jsonResponse(w, map[string]any{
			"final_url": req.URL,
			"plugin_suggestion": "reuters-radar",
			"looks_like_feed": false,
			"note": "Free Reuters Radar mode: GDELT DOC 2.0 is the primary discovery source and Google News RSS is the fallback. It publishes metadata and source links, not mirrored Reuters article bodies.",
		})
		return
	}
	data, finalURL, err := h.fetch.Get(r.Context(), req.URL)
	if err != nil {
		http.Error(w, err.Error(), 502)
		return
	}
	looks := looksLikeFeed(data)
	discovered := ""
	if !looks {
		discovered = discoverFeed(data, finalURL)
	}
	jsonResponse(w, map[string]any{"final_url": finalURL, "bytes": len(data), "looks_like_feed": looks, "discovered_feed": discovered})
}

func looksLikeFeed(data []byte) bool {
	s := strings.ToLower(string(data[:min(len(data), 4096)]))
	return strings.Contains(s, "<rss") || strings.Contains(s, "<feed") || strings.Contains(s, "<rdf:rdf")
}

var linkTagRE = regexp.MustCompile(`(?is)<link\b[^>]*>`)
var attrRE = regexp.MustCompile(`(?is)([a-zA-Z_:][-a-zA-Z0-9_:.]*)\s*=\s*["']([^"']*)["']`)

func discoverFeed(data []byte, base string) string {
	for _, raw := range linkTagRE.FindAllString(string(data), 64) {
		attrs := map[string]string{}
		for _, m := range attrRE.FindAllStringSubmatch(raw, -1) {
			attrs[strings.ToLower(m[1])] = m[2]
		}
		rel := strings.ToLower(attrs["rel"])
		typ := strings.ToLower(attrs["type"])
		if !strings.Contains(rel, "alternate") || !(strings.Contains(typ, "rss") || strings.Contains(typ, "atom") || strings.Contains(typ, "xml")) {
			continue
		}
		ref, err := url.Parse(attrs["href"])
		if err != nil || ref.String() == "" {
			continue
		}
		b, err := url.Parse(base)
		if err == nil {
			return b.ResolveReference(ref).String()
		}
		return ref.String()
	}
	return ""
}

func jsonResponse(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	json.NewEncoder(w).Encode(v)
}

func min(a, b int) int {
	if a < b { return a }
	return b
}
