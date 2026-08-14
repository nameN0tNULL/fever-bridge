package fulltext

import (
	"bytes"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
	"unicode"

	xhtml "golang.org/x/net/html"
)

const MorssLitePlugin = "morss-lite"

// Extractor is a pluggable article-body extractor. Implementations receive the
// raw document, its final URL, and an optional simple selector override.
type Extractor interface {
	ID() string
	Extract(raw []byte, pageURL, selector string) (string, error)
}

var (
	registryMu sync.RWMutex
	registry   = map[string]Extractor{}
)

func Register(extractor Extractor) {
	registryMu.Lock()
	defer registryMu.Unlock()
	if extractor == nil || strings.TrimSpace(extractor.ID()) == "" {
		panic("fulltext: invalid extractor")
	}
	id := extractor.ID()
	if _, exists := registry[id]; exists {
		panic("fulltext: duplicate extractor " + id)
	}
	registry[id] = extractor
}

func Get(id string) (Extractor, bool) {
	registryMu.RLock()
	defer registryMu.RUnlock()
	extractor, ok := registry[id]
	return extractor, ok
}

func IDs() []string {
	registryMu.RLock()
	defer registryMu.RUnlock()
	ids := make([]string, 0, len(registry))
	for id := range registry {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func DefaultPluginID() string {
	if id := strings.TrimSpace(os.Getenv("FULLTEXT_PLUGIN")); id != "" {
		return id
	}
	return MorssLitePlugin
}

// Extract preserves the historical FeverBridge API. Extraction failures return
// an empty string so callers can keep the feed-provided content as fallback.
func Extract(raw []byte, pageURL string) string {
	return ExtractSelector(raw, pageURL, "")
}

// ExtractSelector runs the configured full-text plugin with an optional simple
// selector. Unsupported or unmatched selectors fall back to automatic scoring.
func ExtractSelector(raw []byte, pageURL, selector string) string {
	out, err := ExtractWith(DefaultPluginID(), raw, pageURL, selector)
	if err != nil {
		return ""
	}
	return out
}

func ExtractWith(pluginID string, raw []byte, pageURL, selector string) (string, error) {
	extractor, ok := Get(pluginID)
	if !ok {
		return "", fmt.Errorf("unknown full-text plugin %q", pluginID)
	}
	return extractor.Extract(raw, pageURL, selector)
}

// morssLite is an independent Go implementation inspired by the article
// scoring ideas used by pictuga/morss: semantic/class hints, text weight,
// link-density penalties, score propagation and common-ancestor selection.
// No morss source code is copied; morss itself is AGPL-3.0-or-later.
type morssLite struct{}

func (morssLite) ID() string { return MorssLitePlugin }

func init() { Register(morssLite{}) }

var (
	goodHintRE = regexp.MustCompile(`(?i)(article|content|entry|post|story|editorial|main|body|text|reader)`)
	badHintRE  = regexp.MustCompile(`(?i)(comment|footer|sidebar|share|social|promo|related|recommend|advert|banner|nav|menu|cookie|modal|popup|subscribe|author-card|pagination|widget)`)
)

var dangerousTags = map[string]bool{
	"head": true, "script": true, "style": true, "iframe": true,
	"object": true, "embed": true, "link": true, "meta": true,
	"noscript": true, "template": true, "form": true, "input": true,
	"textarea": true, "button": true, "select": true, "option": true,
	"canvas": true, "svg": true,
}

var junkTags = map[string]bool{
	"nav": true, "aside": true, "footer": true,
}

var positiveTags = map[string]float64{
	"article": 6, "main": 5, "section": 3, "p": 4,
	"blockquote": 4, "pre": 4, "figcaption": 3,
	"h1": 2, "h2": 2, "h3": 2,
}

type metric struct {
	units     int
	linkUnits int
	images    int
	elements  int
}

func (m morssLite) Extract(raw []byte, pageURL, selector string) (string, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return "", fmt.Errorf("empty document")
	}
	doc, err := xhtml.Parse(bytes.NewReader(raw))
	if err != nil {
		return "", fmt.Errorf("parse HTML: %w", err)
	}

	metrics := map[*xhtml.Node]metric{}
	measure(doc, metrics)

	var best *xhtml.Node
	if strings.TrimSpace(selector) != "" {
		best = findBySimpleSelector(doc, selector)
		if best != nil && !acceptable(metrics[best], 25, 0.55) {
			best = nil
		}
	}
	if best == nil {
		best = bestScoredNode(doc, metrics)
	}
	if best == nil {
		best = semanticFallback(doc, metrics)
	}
	if best == nil {
		return "", fmt.Errorf("no article candidate")
	}

	candidate := cloneNode(best)
	base, _ := url.Parse(pageURL)
	cleanTree(candidate, base)

	post := map[*xhtml.Node]metric{}
	finalMetric := measure(candidate, post)
	if !acceptable(finalMetric, 45, 0.35) {
		return "", fmt.Errorf("article candidate rejected: units=%d link_density=%.2f", finalMetric.units, density(finalMetric))
	}

	var out bytes.Buffer
	if err := xhtml.Render(&out, candidate); err != nil {
		return "", fmt.Errorf("render article: %w", err)
	}
	return strings.TrimSpace(out.String()), nil
}

func measure(n *xhtml.Node, cache map[*xhtml.Node]metric) metric {
	if n == nil {
		return metric{}
	}
	if n.Type == xhtml.ElementNode && dangerousTags[strings.ToLower(n.Data)] {
		cache[n] = metric{}
		return metric{}
	}
	if n.Type == xhtml.TextNode {
		m := metric{units: countUnits(n.Data)}
		cache[n] = m
		return m
	}

	m := metric{}
	for child := n.FirstChild; child != nil; child = child.NextSibling {
		cm := measure(child, cache)
		m.units += cm.units
		m.linkUnits += cm.linkUnits
		m.images += cm.images
		m.elements += cm.elements
	}
	if n.Type == xhtml.ElementNode {
		m.elements++
		if strings.EqualFold(n.Data, "img") {
			m.images++
		}
		if strings.EqualFold(n.Data, "a") {
			m.linkUnits = m.units
		}
	}
	cache[n] = m
	return m
}

func countUnits(s string) int {
	units := 0
	inWord := false
	for _, r := range s {
		if isCJK(r) {
			if inWord {
				units++
				inWord = false
			}
			units++
			continue
		}
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			inWord = true
			continue
		}
		if inWord {
			units++
			inWord = false
		}
	}
	if inWord {
		units++
	}
	return units
}

func isCJK(r rune) bool {
	return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul)
}

func bestScoredNode(root *xhtml.Node, metrics map[*xhtml.Node]metric) *xhtml.Node {
	scores := map[*xhtml.Node]float64{}
	var visit func(*xhtml.Node)
	visit = func(n *xhtml.Node) {
		if n.Type == xhtml.ElementNode {
			s := ownScore(n, metrics[n])
			if s > 0 {
				factor := 1.0
				for cur, depth := n, 0; cur != nil && depth < 4; cur, depth = cur.Parent, depth+1 {
					if cur.Type == xhtml.ElementNode {
						scores[cur] += s * factor
					}
					factor *= 0.5
				}
			} else if s < 0 {
				scores[n] += s
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			visit(c)
		}
	}
	visit(root)

	type ranked struct {
		n     *xhtml.Node
		score float64
	}
	var candidates []ranked
	for n, score := range scores {
		if n.Type != xhtml.ElementNode || dangerousTags[strings.ToLower(n.Data)] {
			continue
		}
		if score >= 5 && acceptable(metrics[n], 20, 0.65) {
			candidates = append(candidates, ranked{n: n, score: score})
		}
	}
	if len(candidates) == 0 {
		return nil
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].score > candidates[j].score })
	best := candidates[0].n
	if len(candidates) > 1 {
		if common := commonAncestor(candidates[0].n, candidates[1].n, 3); common != nil {
			tag := strings.ToLower(common.Data)
			cm := metrics[common]
			bm := metrics[best]
			if tag != "html" && tag != "body" && acceptable(cm, 30, 0.5) && cm.units <= maxInt(bm.units*4, 250) {
				best = common
			}
		}
	}
	return best
}

func ownScore(n *xhtml.Node, m metric) float64 {
	if n == nil || n.Type != xhtml.ElementNode || m.units == 0 {
		return 0
	}
	tag := strings.ToLower(n.Data)
	if dangerousTags[tag] {
		return -10
	}
	score := positiveTags[tag]
	if junkTags[tag] {
		score -= 5
	}
	if tag == "a" {
		score -= 2
	}
	hints := strings.ToLower(attr(n, "class") + " " + attr(n, "id") + " " + attr(n, "role") + " " + attr(n, "itemprop"))
	if goodHintRE.MatchString(hints) {
		score += 3
	}
	if badHintRE.MatchString(hints) {
		score -= 4
	}
	bonus := m.units / 10
	if bonus > 3 {
		bonus = 3
	}
	score += float64(bonus)

	d := density(m)
	if d > 0 {
		score *= 1 - minFloat(0.9, d*1.8)
	}
	if d > 0.8 {
		score -= 4
	}
	return score
}

func semanticFallback(root *xhtml.Node, metrics map[*xhtml.Node]metric) *xhtml.Node {
	var best *xhtml.Node
	bestUnits := 0
	var visit func(*xhtml.Node)
	visit = func(n *xhtml.Node) {
		if n.Type == xhtml.ElementNode {
			tag := strings.ToLower(n.Data)
			if tag == "article" || tag == "main" {
				m := metrics[n]
				if acceptable(m, 40, 0.4) && m.units > bestUnits {
					best = n
					bestUnits = m.units
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			visit(c)
		}
	}
	visit(root)
	return best
}

func acceptable(m metric, minUnits int, maxDensity float64) bool {
	if m.units < minUnits {
		return false
	}
	if m.units-m.linkUnits < minUnits/2 {
		return false
	}
	return density(m) <= maxDensity
}

func density(m metric) float64 {
	if m.units <= 0 {
		return 1
	}
	return float64(m.linkUnits) / float64(m.units)
}

func commonAncestor(a, b *xhtml.Node, maxDepth int) *xhtml.Node {
	seen := map[*xhtml.Node]bool{}
	for cur, depth := a, 0; cur != nil && depth <= maxDepth; cur, depth = cur.Parent, depth+1 {
		seen[cur] = true
	}
	for cur, depth := b, 0; cur != nil && depth <= maxDepth; cur, depth = cur.Parent, depth+1 {
		if seen[cur] {
			return cur
		}
	}
	return nil
}

func cleanTree(root *xhtml.Node, base *url.URL) {
	if root == nil {
		return
	}
	for child := root.FirstChild; child != nil; {
		next := child.NextSibling
		if shouldDrop(child) {
			root.RemoveChild(child)
			child = next
			continue
		}
		cleanTree(child, base)
		if child.Parent == root && shouldDropAfterClean(child) {
			root.RemoveChild(child)
		}
		child = next
	}
	if root.Type == xhtml.ElementNode {
		sanitizeAttributes(root, base)
	}
}

func shouldDrop(n *xhtml.Node) bool {
	if n == nil {
		return true
	}
	if n.Type == xhtml.CommentNode || n.Type == xhtml.DoctypeNode {
		return true
	}
	if n.Type != xhtml.ElementNode {
		return false
	}
	tag := strings.ToLower(n.Data)
	return dangerousTags[tag] || junkTags[tag]
}

func shouldDropAfterClean(n *xhtml.Node) bool {
	if n == nil || n.Type != xhtml.ElementNode {
		return false
	}
	m := map[*xhtml.Node]metric{}
	value := measure(n, m)
	if value.units == 0 && value.images == 0 && !isVoidTag(n.Data) {
		return true
	}
	if value.elements > 3 && value.units > 0 && density(value) > 0.8 {
		return true
	}
	hints := strings.ToLower(attr(n, "class") + " " + attr(n, "id"))
	if badHintRE.MatchString(hints) && (value.units < 80 || density(value) > 0.45) {
		return true
	}
	return false
}

func isVoidTag(tag string) bool {
	switch strings.ToLower(tag) {
	case "img", "br", "hr", "source":
		return true
	default:
		return false
	}
}

func sanitizeAttributes(n *xhtml.Node, base *url.URL) {
	if n == nil || n.Type != xhtml.ElementNode {
		return
	}
	lazySrc := attr(n, "data-src")
	var kept []xhtml.Attribute
	for _, a := range n.Attr {
		key := strings.ToLower(a.Key)
		var value string
		switch key {
		case "href":
			value = safeURL(a.Val, base, true)
		case "src":
			value = safeURL(a.Val, base, false)
		case "title", "alt", "width", "height":
			value = strings.TrimSpace(a.Val)
		default:
			continue
		}
		if value != "" {
			kept = append(kept, xhtml.Attribute{Key: key, Val: value})
		}
	}
	if strings.EqualFold(n.Data, "img") && !hasAttr(kept, "src") && lazySrc != "" {
		if value := safeURL(lazySrc, base, false); value != "" {
			kept = append(kept, xhtml.Attribute{Key: "src", Val: value})
		}
	}
	n.Attr = kept
}

func safeURL(raw string, base *url.URL, allowContact bool) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	lower := strings.ToLower(raw)
	if strings.HasPrefix(lower, "javascript:") || strings.HasPrefix(lower, "data:") || strings.HasPrefix(lower, "vbscript:") {
		return ""
	}
	ref, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	if ref.IsAbs() {
		scheme := strings.ToLower(ref.Scheme)
		if scheme == "http" || scheme == "https" || (allowContact && (scheme == "mailto" || scheme == "tel")) {
			return ref.String()
		}
		return ""
	}
	if base == nil {
		return ref.String()
	}
	return base.ResolveReference(ref).String()
}

func attr(n *xhtml.Node, key string) string {
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, key) {
			return a.Val
		}
	}
	return ""
}

func hasAttr(attrs []xhtml.Attribute, key string) bool {
	for _, a := range attrs {
		if strings.EqualFold(a.Key, key) {
			return true
		}
	}
	return false
}

func cloneNode(n *xhtml.Node) *xhtml.Node {
	if n == nil {
		return nil
	}
	copy := &xhtml.Node{Type: n.Type, DataAtom: n.DataAtom, Data: n.Data, Namespace: n.Namespace}
	copy.Attr = append([]xhtml.Attribute(nil), n.Attr...)
	for child := n.FirstChild; child != nil; child = child.NextSibling {
		copy.AppendChild(cloneNode(child))
	}
	return copy
}

func findBySimpleSelector(root *xhtml.Node, selector string) *xhtml.Node {
	selector = strings.TrimSpace(selector)
	if selector == "" || strings.ContainsAny(selector, " >+~,:") {
		return nil
	}
	var found *xhtml.Node
	var visit func(*xhtml.Node)
	visit = func(n *xhtml.Node) {
		if found != nil {
			return
		}
		if n.Type == xhtml.ElementNode && matchesSimpleSelector(n, selector) {
			found = n
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			visit(c)
		}
	}
	visit(root)
	return found
}

func matchesSimpleSelector(n *xhtml.Node, selector string) bool {
	if strings.HasPrefix(selector, "#") {
		return attr(n, "id") == strings.TrimPrefix(selector, "#")
	}
	if strings.HasPrefix(selector, ".") {
		return hasClass(n, strings.TrimPrefix(selector, "."))
	}
	if open := strings.Index(selector, "["); open >= 0 && strings.HasSuffix(selector, "]") {
		tag := strings.TrimSpace(selector[:open])
		inside := strings.TrimSpace(selector[open+1 : len(selector)-1])
		key, value, ok := strings.Cut(inside, "=")
		if !ok {
			return (tag == "" || strings.EqualFold(n.Data, tag)) && attr(n, strings.TrimSpace(key)) != ""
		}
		value = strings.Trim(strings.TrimSpace(value), `"'`)
		return (tag == "" || strings.EqualFold(n.Data, tag)) && attr(n, strings.TrimSpace(key)) == value
	}
	if tag, class, ok := strings.Cut(selector, "."); ok {
		return strings.EqualFold(n.Data, tag) && hasClass(n, class)
	}
	return strings.EqualFold(n.Data, selector)
}

func hasClass(n *xhtml.Node, class string) bool {
	for _, current := range strings.Fields(attr(n, "class")) {
		if current == class {
			return true
		}
	}
	return false
}

func minFloat(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
