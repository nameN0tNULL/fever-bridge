package translation

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

type Translator interface {
	TranslateHTML(ctx context.Context, html, sourceLang, targetLang string) (string, error)
}

type Noop struct{}

func (Noop) TranslateHTML(_ context.Context, html, _, _ string) (string, error) { return html, nil }

type Webhook struct {
	URL   string
	Token string
	HTTP  *http.Client
}

func FromEnv() Translator {
	u := strings.TrimSpace(os.Getenv("TRANSLATION_WEBHOOK_URL"))
	if u == "" {
		return nil
	}
	return &Webhook{URL: u, Token: os.Getenv("TRANSLATION_WEBHOOK_TOKEN"), HTTP: &http.Client{Timeout: 45 * time.Second}}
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

func (w *Webhook) TranslateHTML(ctx context.Context, html, sourceLang, targetLang string) (string, error) {
	payload, err := json.Marshal(request{Text: html, Format: "html", SourceLang: sourceLang, TargetLang: targetLang})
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
		return "", fmt.Errorf("translation webhook: status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var out response
	if err := json.Unmarshal(body, &out); err != nil {
		return "", err
	}
	if strings.TrimSpace(out.Text) == "" {
		return "", fmt.Errorf("translation webhook returned empty text")
	}
	return out.Text, nil
}

func BilingualHTML(chinese, english string) string {
	return `<div class="feverbridge-bilingual"><section lang="zh-CN"><h3>中文</h3>` + chinese + `</section><hr><section lang="en"><h3>English</h3>` + english + `</section></div>`
}
