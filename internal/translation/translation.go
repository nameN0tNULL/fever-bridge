package translation

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"
)

type Translator interface {
	TranslateHTML(ctx context.Context, html, sourceLang, targetLang string) (string, error)
}

type Noop struct{}

func (Noop) TranslateHTML(_ context.Context, html, _, _ string) (string, error) { return html, nil }

type Chain []Translator

func (c Chain) TranslateHTML(ctx context.Context, input, sourceLang, targetLang string) (string, error) {
	var errs []string
	for _, tr := range c {
		if tr == nil {
			continue
		}
		out, err := tr.TranslateHTML(ctx, input, sourceLang, targetLang)
		if err == nil && strings.TrimSpace(out) != "" {
			return out, nil
		}
		if err != nil {
			errs = append(errs, err.Error())
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
	}
	if len(errs) == 0 {
		return "", fmt.Errorf("no translation provider is configured")
	}
	return "", fmt.Errorf("all translation providers failed: %s", strings.Join(errs, "; "))
}

type cached struct {
	text    string
	expires time.Time
}

type Webhook struct {
	URL   string
	Token string
	HTTP  *http.Client

	mu           sync.Mutex
	cache        map[string]cached
	blockedUntil time.Time
	blockedReason string
}

type Azure struct {
	Endpoint string
	Key      string
	Region   string
	HTTP     *http.Client

	mu    sync.Mutex
	cache map[string]cached
}

func FromEnv() Translator {
	providers := make(Chain, 0, 2)
	if u := strings.TrimSpace(os.Getenv("TRANSLATION_WEBHOOK_URL")); u != "" {
		providers = append(providers, &Webhook{
			URL:   u,
			Token: os.Getenv("TRANSLATION_WEBHOOK_TOKEN"),
			HTTP:  &http.Client{Timeout: 45 * time.Second},
			cache: map[string]cached{},
		})
	}
	if key := strings.TrimSpace(os.Getenv("AZURE_TRANSLATOR_KEY")); key != "" {
		endpoint := strings.TrimSpace(os.Getenv("AZURE_TRANSLATOR_ENDPOINT"))
		if endpoint == "" {
			endpoint = "https://api.cognitive.microsofttranslator.com"
		}
		providers = append(providers, &Azure{
			Endpoint: endpoint,
			Key:      key,
			Region:   strings.TrimSpace(os.Getenv("AZURE_TRANSLATOR_REGION")),
			HTTP:     &http.Client{Timeout: 30 * time.Second},
			cache:    map[string]cached{},
		})
	}
	switch len(providers) {
	case 0:
		return nil
	case 1:
		return providers[0]
	default:
		return providers
	}
}

type request struct {
	Text       string `json:"text"`
	Format     string `json:"format"`
	SourceLang string `json:"source_lang"`
	TargetLang string `json:"target_lang"`
}

type response struct {
	Text string `json:"text"`
}

func (w *Webhook) TranslateHTML(ctx context.Context, input, sourceLang, targetLang string) (string, error) {
	key := cacheKey(input, sourceLang, targetLang)
	if text, ok := cacheLookup(&w.mu, w.cache, key); ok {
		return text, nil
	}
	if reason, blocked := w.blocked(); blocked {
		return "", fmt.Errorf("translation webhook temporarily disabled after quota exhaustion: %s", reason)
	}

	payload, err := json.Marshal(request{Text: input, Format: "html", SourceLang: sourceLang, TargetLang: targetLang})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.URL, bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if w.Token != "" {
		req.Header.Set("Authorization", "Bearer "+w.Token)
	}
	client := w.HTTP
	if client == nil {
		client = &http.Client{Timeout: 45 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		message := strings.TrimSpace(string(body))
		if isDailyQuotaError(message) {
			w.blockFor(time.Hour, message)
		}
		return "", fmt.Errorf("translation webhook: status %d: %s", resp.StatusCode, message)
	}
	var out response
	if err := json.Unmarshal(body, &out); err != nil {
		return "", err
	}
	if strings.TrimSpace(out.Text) == "" {
		return "", fmt.Errorf("translation webhook returned empty text")
	}
	cacheStore(&w.mu, &w.cache, key, out.Text)
	return out.Text, nil
}

func (w *Webhook) blocked() (string, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if time.Now().Before(w.blockedUntil) {
		return w.blockedReason, true
	}
	return "", false
}

func (w *Webhook) blockFor(d time.Duration, reason string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.blockedUntil = time.Now().Add(d)
	w.blockedReason = reason
}

func isDailyQuotaError(message string) bool {
	v := strings.ToLower(message)
	return strings.Contains(v, "daily free allocation") || strings.Contains(v, "10,000 neurons") || strings.Contains(v, "4006") || strings.Contains(v, "3036")
}

var (
	reScriptStyle = regexp.MustCompile(`(?is)<(?:script|style|noscript)\b[^>]*>.*?</(?:script|style|noscript)\s*>`)
	reBreak       = regexp.MustCompile(`(?is)<br\s*/?>`)
	reBlockEnd    = regexp.MustCompile(`(?is)</(?:p|div|article|section|blockquote|li|pre|h[1-6]|tr)\s*>`)
	reTag         = regexp.MustCompile(`(?is)<[^>]+>`)
	reSpaces      = regexp.MustCompile(`[ \t\f\v]+`)
	reNewlines    = regexp.MustCompile(`\n{3,}`)
)

func (a *Azure) TranslateHTML(ctx context.Context, input, sourceLang, targetLang string) (string, error) {
	if strings.TrimSpace(a.Key) == "" {
		return "", fmt.Errorf("Azure Translator key is missing")
	}
	key := cacheKey(input, sourceLang, targetLang)
	if text, ok := cacheLookup(&a.mu, a.cache, key); ok {
		return text, nil
	}

	plain := htmlToPlainText(input)
	if plain == "" {
		return "", fmt.Errorf("Azure Translator input is empty after HTML cleanup")
	}
	chunks := splitText(plain, 4500)
	translated := make([]string, 0, len(chunks))
	for _, chunk := range chunks {
		text, err := a.translateChunk(ctx, chunk, sourceLang, targetLang)
		if err != nil {
			return "", err
		}
		translated = append(translated, text)
	}
	out := paragraphsHTML(translated)
	if strings.TrimSpace(out) == "" {
		return "", fmt.Errorf("Azure Translator returned empty text")
	}
	cacheStore(&a.mu, &a.cache, key, out)
	return out, nil
}

func (a *Azure) translateChunk(ctx context.Context, text, sourceLang, targetLang string) (string, error) {
	endpoint := strings.TrimRight(strings.TrimSpace(a.Endpoint), "/")
	if endpoint == "" {
		endpoint = "https://api.cognitive.microsofttranslator.com"
	}
	u, err := url.Parse(endpoint + "/translate")
	if err != nil {
		return "", err
	}
	q := u.Query()
	q.Set("api-version", "3.0")
	q.Set("from", azureLanguage(sourceLang))
	q.Set("to", azureLanguage(targetLang))
	u.RawQuery = q.Encode()

	payload, err := json.Marshal([]struct {
		Text string `json:"Text"`
	}{{Text: text}})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("Ocp-Apim-Subscription-Key", a.Key)
	if strings.TrimSpace(a.Region) != "" {
		req.Header.Set("Ocp-Apim-Subscription-Region", strings.TrimSpace(a.Region))
	}
	client := a.HTTP
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("Azure Translator request: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("Azure Translator: status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var result []struct {
		Translations []struct {
			Text string `json:"text"`
		} `json:"translations"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return "", fmt.Errorf("Azure Translator response: %w", err)
	}
	if len(result) == 0 || len(result[0].Translations) == 0 || strings.TrimSpace(result[0].Translations[0].Text) == "" {
		return "", fmt.Errorf("Azure Translator returned empty translation")
	}
	return strings.TrimSpace(result[0].Translations[0].Text), nil
}

func azureLanguage(lang string) string {
	v := strings.ToLower(strings.TrimSpace(lang))
	switch {
	case strings.HasPrefix(v, "zh"):
		return "zh-Hans"
	case strings.HasPrefix(v, "en"):
		return "en"
	default:
		return strings.TrimSpace(lang)
	}
}

func htmlToPlainText(input string) string {
	s := reScriptStyle.ReplaceAllString(input, " ")
	s = reBreak.ReplaceAllString(s, "\n")
	s = reBlockEnd.ReplaceAllString(s, "\n\n")
	s = reTag.ReplaceAllString(s, " ")
	s = html.UnescapeString(s)
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = reSpaces.ReplaceAllString(s, " ")
	lines := strings.Split(s, "\n")
	for i := range lines {
		lines[i] = strings.TrimSpace(lines[i])
	}
	s = strings.Join(lines, "\n")
	s = reNewlines.ReplaceAllString(s, "\n\n")
	return strings.TrimSpace(s)
}

func splitText(text string, limit int) []string {
	if limit <= 0 {
		limit = 4500
	}
	paragraphs := strings.Split(text, "\n\n")
	var chunks []string
	var current []rune
	flush := func() {
		if len(current) == 0 {
			return
		}
		chunks = append(chunks, strings.TrimSpace(string(current)))
		current = nil
	}
	for _, p := range paragraphs {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		runes := []rune(p)
		for len(runes) > limit {
			if len(current) > 0 {
				flush()
			}
			chunks = append(chunks, strings.TrimSpace(string(runes[:limit])))
			runes = runes[limit:]
		}
		if len(runes) == 0 {
			continue
		}
		separator := 0
		if len(current) > 0 {
			separator = 2
		}
		if len(current)+separator+len(runes) > limit {
			flush()
		}
		if len(current) > 0 {
			current = append(current, '\n', '\n')
		}
		current = append(current, runes...)
	}
	flush()
	return chunks
}

func paragraphsHTML(parts []string) string {
	var b strings.Builder
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		b.WriteString("<p>")
		b.WriteString(strings.ReplaceAll(html.EscapeString(part), "\n", "<br>"))
		b.WriteString("</p>")
	}
	return b.String()
}

func cacheLookup(mu *sync.Mutex, cache map[string]cached, key string) (string, bool) {
	now := time.Now()
	mu.Lock()
	defer mu.Unlock()
	if c, ok := cache[key]; ok && now.Before(c.expires) {
		return c.text, true
	}
	return "", false
}

func cacheStore(mu *sync.Mutex, cache *map[string]cached, key, text string) {
	now := time.Now()
	mu.Lock()
	defer mu.Unlock()
	if *cache == nil {
		*cache = map[string]cached{}
	}
	if len(*cache) >= 512 {
		for k, c := range *cache {
			if now.After(c.expires) {
				delete(*cache, k)
			}
		}
		if len(*cache) >= 512 {
			*cache = map[string]cached{}
		}
	}
	(*cache)[key] = cached{text: text, expires: now.Add(12 * time.Hour)}
}

func cacheKey(text, sourceLang, targetLang string) string {
	h := sha256.Sum256([]byte(sourceLang + "\x00" + targetLang + "\x00" + text))
	return hex.EncodeToString(h[:])
}

func BilingualHTML(chinese, english string) string {
	return `<div class="feverbridge-bilingual"><section lang="zh-CN"><h3>中文</h3>` + chinese + `</section><hr><section lang="en"><h3>English</h3>` + english + `</section></div>`
}

// PlainTextHTML renders the readable text of a translated title.
func PlainTextHTML(input string) string {return htmlToPlainText(input)}

// Includes short English headlines that the body-only heuristic skips.
func NeedsChineseTranslation(input string)bool{
	plain:=htmlToPlainText(input);latin,han:=0,0
	for _,r:=range plain{if unicode.In(r,unicode.Han){han++}else if unicode.IsLetter(r)&&unicode.In(r,unicode.Latin){latin++}}
	return latin>=3&&latin>=han*2
}
