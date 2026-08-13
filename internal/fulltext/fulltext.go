package fulltext

import (
	"html"
	"net/url"
	"regexp"
	"strings"
)

var (
	reDanger  = regexp.MustCompile(`(?is)<(?:script|style|iframe|form|noscript)\b[^>]*>.*?</(?:script|style|iframe|form|noscript)\s*>`)
	reEvent   = regexp.MustCompile(`(?i)\s+on[a-z]+\s*=\s*(?:"[^"]*"|'[^']*'|[^\s>]+)`)
	reArticle = regexp.MustCompile(`(?is)<article\b[^>]*>(.*?)</article>`)
	reMain    = regexp.MustCompile(`(?is)<main\b[^>]*>(.*?)</main>`)
	reBody    = regexp.MustCompile(`(?is)<body\b[^>]*>(.*?)</body>`)
	reAttrDQ  = regexp.MustCompile(`(?i)(href|src)\s*=\s*"([^"]*)"`)
	reAttrSQ  = regexp.MustCompile(`(?i)(href|src)\s*=\s*'([^']*)'`)
)

func Extract(raw []byte, pageURL string) string {
	s := string(raw)
	body := firstMatch(reArticle, s)
	if body == "" {
		body = firstMatch(reMain, s)
	}
	if body == "" {
		body = firstMatch(reBody, s)
	}
	if body == "" {
		body = s
	}
	body = reDanger.ReplaceAllString(body, "")
	body = reEvent.ReplaceAllString(body, "")
	body = absolutize(body, pageURL, reAttrDQ, `"`)
	body = absolutize(body, pageURL, reAttrSQ, `'`)
	return strings.TrimSpace(body)
}

func firstMatch(re *regexp.Regexp, s string) string {
	m := re.FindStringSubmatch(s)
	if len(m) >= 2 {
		return m[1]
	}
	return ""
}

func absolutize(s, pageURL string, re *regexp.Regexp, quote string) string {
	base, err := url.Parse(pageURL)
	if err != nil {
		return s
	}
	return re.ReplaceAllStringFunc(s, func(m string) string {
		parts := re.FindStringSubmatch(m)
		if len(parts) != 3 {
			return m
		}
		raw := html.UnescapeString(strings.TrimSpace(parts[2]))
		lower := strings.ToLower(raw)
		if raw == "" || strings.HasPrefix(raw, "#") || strings.HasPrefix(lower, "data:") || strings.HasPrefix(lower, "mailto:") || strings.HasPrefix(lower, "javascript:") {
			if strings.HasPrefix(lower, "javascript:") {
				return parts[1] + "=" + quote + "#" + quote
			}
			return m
		}
		ref, err := url.Parse(raw)
		if err != nil {
			return m
		}
		abs := base.ResolveReference(ref).String()
		return parts[1] + "=" + quote + html.EscapeString(abs) + quote
	})
}
