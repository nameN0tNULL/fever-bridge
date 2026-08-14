package translation

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"
	"unicode"
)

const (
	defaultGeminiModel   = "gemini-3.1-flash-lite"
	geminiChunkRunes     = 8000
	geminiPackRunes      = 28000
	geminiMaxOutputToken = 65536
)

var geminiRetryDelays = []time.Duration{
	1 * time.Second,
	2 * time.Second,
	4 * time.Second,
	8 * time.Second,
	16 * time.Second,
	32 * time.Second,
	60 * time.Second,
}

// BatchDocument is one source article to translate. HTML is converted to
// readable plain text before being sent to Gemini; the original HTML remains
// local and is used for the English half of BilingualHTML.
type BatchDocument struct {
	ID   string
	HTML string
}

// Gemini calls the standard generateContent endpoint. FeverBridge provides the
// asynchronous job lifecycle; Google's paid Batch API is intentionally not
// required, so this works with the standard Gemini free tier when available.
type Gemini struct {
	APIKey   string
	Model    string
	Endpoint string
	HTTP     *http.Client
}

func GeminiFromEnv() *Gemini {
	key := strings.TrimSpace(os.Getenv("GEMINI_API_KEY"))
	if key == "" {
		return nil
	}
	model := strings.TrimSpace(os.Getenv("GEMINI_MODEL"))
	if model == "" {
		model = defaultGeminiModel
	}
	return &Gemini{
		APIKey: key,
		Model:  model,
		HTTP:   &http.Client{Timeout: 90 * time.Second},
	}
}

type geminiTask struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

type geminiOutput struct {
	Translations []struct {
		ID         string `json:"id"`
		Translated string `json:"translated"`
	} `json:"translations"`
}

type geminiResponse struct {
	Candidates []struct {
		Content struct {
			Parts []struct {
				Text string `json:"text"`
			} `json:"parts"`
		} `json:"content"`
		FinishReason string `json:"finishReason"`
	} `json:"candidates"`
}

// TranslateBatchHTML translates a logical batch of documents. Very long
// articles are chunked and packs are kept deliberately below the model's
// output ceiling. To the caller this is still one source-level translation
// job; internally it may use several generateContent requests.
//
// The returned map can contain successfully completed documents even if a
// later pack fails. Callers can use another provider only for the missing IDs.
func (g *Gemini) TranslateBatchHTML(ctx context.Context, docs []BatchDocument, sourceLang, targetLang string) (map[string]string, error) {
	if g == nil || strings.TrimSpace(g.APIKey) == "" {
		return nil, fmt.Errorf("Gemini API key is not configured")
	}
	if len(docs) == 0 {
		return map[string]string{}, nil
	}

	tasks := make([]geminiTask, 0, len(docs))
	chunksByDoc := make(map[string][]string, len(docs))
	for _, doc := range docs {
		plain := htmlToPlainText(doc.HTML)
		if strings.TrimSpace(plain) == "" {
			continue
		}
		chunks := splitText(plain, geminiChunkRunes)
		for i, chunk := range chunks {
			chunkID := fmt.Sprintf("%s::%04d", doc.ID, i)
			tasks = append(tasks, geminiTask{ID: chunkID, Text: chunk})
			chunksByDoc[doc.ID] = append(chunksByDoc[doc.ID], chunkID)
		}
	}
	if len(tasks) == 0 {
		return map[string]string{}, nil
	}

	translatedChunks := map[string]string{}
	packs := packGeminiTasks(tasks, geminiPackRunes)
	var firstErr error
	for _, pack := range packs {
		out, err := g.translatePack(ctx, pack, sourceLang, targetLang)
		if err != nil {
			firstErr = err
			break
		}
		for id, text := range out {
			translatedChunks[id] = text
		}
	}

	results := map[string]string{}
	for _, doc := range docs {
		ids := chunksByDoc[doc.ID]
		if len(ids) == 0 {
			continue
		}
		parts := make([]string, 0, len(ids))
		complete := true
		for _, id := range ids {
			text := strings.TrimSpace(translatedChunks[id])
			if text == "" {
				complete = false
				break
			}
			parts = append(parts, text)
		}
		if complete {
			results[doc.ID] = paragraphsHTML(parts)
		}
	}

	if firstErr != nil {
		return results, firstErr
	}
	if len(results) != len(chunksByDoc) {
		return results, fmt.Errorf("Gemini returned incomplete batch: %d/%d document(s)", len(results), len(chunksByDoc))
	}
	return results, nil
}

func (g *Gemini) translatePack(ctx context.Context, tasks []geminiTask, sourceLang, targetLang string) (map[string]string, error) {
	inputJSON, err := json.Marshal(tasks)
	if err != nil {
		return nil, err
	}
	prompt := "Translate every JSON item faithfully from " + sourceLang + " to " + targetLang + ". " +
		"Return only data matching the response schema. Preserve names, URLs, numbers, code identifiers, and paragraph line breaks. " +
		"Do not summarize, omit, explain, label, or add Markdown. Each output id must exactly match its input id.\n\nINPUT JSON:\n" + string(inputJSON)

	body := map[string]any{
		"contents": []any{map[string]any{"parts": []any{map[string]any{"text": prompt}}}},
		"generationConfig": map[string]any{
			"maxOutputTokens":  geminiMaxOutputToken,
			"responseMimeType": "application/json",
			"thinkingConfig":   map[string]any{"thinkingLevel": "minimal"},
			"responseSchema": map[string]any{
				"type": "OBJECT",
				"properties": map[string]any{
					"translations": map[string]any{
						"type": "ARRAY",
						"items": map[string]any{
							"type": "OBJECT",
							"properties": map[string]any{
								"id":         map[string]any{"type": "STRING"},
								"translated": map[string]any{"type": "STRING"},
							},
							"required": []string{"id", "translated"},
						},
					},
				},
				"required": []string{"translations"},
			},
		},
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}

	var lastErr error
	for attempt := 0; ; attempt++ {
		result, retry, err := g.doGenerate(ctx, payload, tasks)
		if err == nil {
			return result, nil
		}
		lastErr = err
		if !retry || attempt >= len(geminiRetryDelays) {
			break
		}
		// Gemini recommends exponential backoff with jitter for transient 429
		// and 5xx errors. Async source jobs can afford longer waits without
		// holding the RSS/Fever client request open.
		delay := geminiRetryDelays[attempt] + time.Duration(rand.IntN(500))*time.Millisecond
		if err := sleepContext(ctx, delay); err != nil {
			return nil, err
		}
	}
	return nil, lastErr
}

func (g *Gemini) doGenerate(ctx context.Context, payload []byte, tasks []geminiTask) (map[string]string, bool, error) {
	endpoint := strings.TrimSpace(g.Endpoint)
	if endpoint == "" {
		model := strings.TrimSpace(g.Model)
		if model == "" {
			model = defaultGeminiModel
		}
		endpoint = "https://generativelanguage.googleapis.com/v1beta/models/" + model + ":generateContent"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-goog-api-key", g.APIKey)

	client := g.HTTP
	if client == nil {
		client = &http.Client{Timeout: 90 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, true, fmt.Errorf("Gemini request: %w", err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		retry := resp.StatusCode == http.StatusRequestTimeout || resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500
		return nil, retry, fmt.Errorf("Gemini: status %d: %s", resp.StatusCode, strings.TrimSpace(string(data)))
	}

	var response geminiResponse
	if err := json.Unmarshal(data, &response); err != nil {
		return nil, false, fmt.Errorf("Gemini response: %w", err)
	}
	if len(response.Candidates) == 0 {
		return nil, false, fmt.Errorf("Gemini returned no candidate")
	}
	var text strings.Builder
	for _, part := range response.Candidates[0].Content.Parts {
		text.WriteString(part.Text)
	}
	if strings.TrimSpace(text.String()) == "" {
		return nil, false, fmt.Errorf("Gemini returned empty candidate text")
	}
	var decoded geminiOutput
	if err := json.Unmarshal([]byte(text.String()), &decoded); err != nil {
		return nil, false, fmt.Errorf("Gemini structured output: %w", err)
	}

	expected := make(map[string]bool, len(tasks))
	for _, task := range tasks {
		expected[task.ID] = true
	}
	out := make(map[string]string, len(decoded.Translations))
	for _, item := range decoded.Translations {
		if !expected[item.ID] || strings.TrimSpace(item.Translated) == "" {
			continue
		}
		out[item.ID] = strings.TrimSpace(item.Translated)
	}
	if len(out) != len(expected) {
		missing := make([]string, 0)
		for id := range expected {
			if out[id] == "" {
				missing = append(missing, id)
			}
		}
		sort.Strings(missing)
		return nil, false, fmt.Errorf("Gemini omitted %d chunk(s): %s", len(missing), strings.Join(missing, ","))
	}
	return out, false, nil
}

func packGeminiTasks(tasks []geminiTask, limit int) [][]geminiTask {
	if limit <= 0 {
		limit = geminiPackRunes
	}
	var packs [][]geminiTask
	var current []geminiTask
	currentRunes := 0
	for _, task := range tasks {
		n := len([]rune(task.Text)) + len([]rune(task.ID)) + 64
		if len(current) > 0 && currentRunes+n > limit {
			packs = append(packs, current)
			current = nil
			currentRunes = 0
		}
		current = append(current, task)
		currentRunes += n
	}
	if len(current) > 0 {
		packs = append(packs, current)
	}
	return packs
}

func sleepContext(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// LooksEnglishHTML is intentionally lightweight. It prevents obvious Chinese
// content from spending translation quota while keeping mixed technical prose
// eligible for English-to-Chinese translation.
func LooksEnglishHTML(input string) bool {
	plain := htmlToPlainText(input)
	latin := 0
	han := 0
	for _, r := range plain {
		switch {
		case unicode.In(r, unicode.Han):
			han++
		case unicode.IsLetter(r) && (r <= unicode.MaxLatin1 || unicode.In(r, unicode.Latin)):
			latin++
		}
	}
	if latin < 24 {
		return false
	}
	return latin >= han*2
}
