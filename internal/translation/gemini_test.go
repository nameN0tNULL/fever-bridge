package translation

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestGeminiTranslateBatchHTML(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls++
		mu.Unlock()
		if got := r.Header.Get("x-goog-api-key"); got != "test-key" {
			t.Fatalf("api key header=%q", got)
		}
		var req map[string]any
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatal(err)
		}
		contents := req["contents"].([]any)
		parts := contents[0].(map[string]any)["parts"].([]any)
		prompt := parts[0].(map[string]any)["text"].(string)
		marker := "INPUT JSON:\n"
		idx := strings.Index(prompt, marker)
		if idx < 0 {
			t.Fatalf("input marker missing")
		}
		var tasks []geminiTask
		if err := json.Unmarshal([]byte(prompt[idx+len(marker):]), &tasks); err != nil {
			t.Fatalf("tasks JSON: %v", err)
		}
		translations := make([]map[string]string, 0, len(tasks))
		for _, task := range tasks {
			translations = append(translations, map[string]string{"id": task.ID, "translated": "译文 " + task.ID})
		}
		structured, _ := json.Marshal(map[string]any{"translations": translations})
		resp := map[string]any{"candidates": []any{map[string]any{"content": map[string]any{"parts": []any{map[string]any{"text": string(structured)}}}, "finishReason": "STOP"}}}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(resp)
	}))
	defer ts.Close()

	g := &Gemini{APIKey: "test-key", Model: "gemini-2.5-flash-lite", Endpoint: ts.URL, HTTP: ts.Client()}
	docs := []BatchDocument{
		{ID: "a", HTML: `<article><p>` + strings.Repeat("English article paragraph. ", 900) + `</p></article>`},
		{ID: "b", HTML: `<p>` + strings.Repeat("Second English document. ", 550) + `</p>`},
	}
	got, err := g.TranslateBatchHTML(context.Background(), docs, "en", "zh-CN")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || !strings.Contains(got["a"], "译文 a::") || !strings.Contains(got["b"], "译文 b::") {
		t.Fatalf("unexpected translations: %#v", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if calls < 2 {
		t.Fatalf("expected a long logical batch to be split into multiple requests, calls=%d", calls)
	}
}

func TestGeminiRetries429(t *testing.T) {
	calls := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			http.Error(w, "rate limited", http.StatusTooManyRequests)
			return
		}
		body, _ := io.ReadAll(r.Body)
		var req struct {
			Contents []struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"contents"`
		}
		if err := json.Unmarshal(body, &req); err != nil {
			t.Fatal(err)
		}
		marker := "INPUT JSON:\n"
		idx := strings.Index(req.Contents[0].Parts[0].Text, marker)
		var tasks []geminiTask
		if err := json.Unmarshal([]byte(req.Contents[0].Parts[0].Text[idx+len(marker):]), &tasks); err != nil {
			t.Fatal(err)
		}
		structured, _ := json.Marshal(map[string]any{"translations": []map[string]string{{"id": tasks[0].ID, "translated": "你好"}}})
		json.NewEncoder(w).Encode(map[string]any{"candidates": []any{map[string]any{"content": map[string]any{"parts": []any{map[string]any{"text": string(structured)}}}}}})
	}))
	defer ts.Close()

	g := &Gemini{APIKey: "test-key", Endpoint: ts.URL, HTTP: ts.Client()}
	got, err := g.TranslateBatchHTML(context.Background(), []BatchDocument{{ID: "x", HTML: "This is enough English text for translation and a retry test."}}, "en", "zh-CN")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got["x"], "你好") || calls != 2 {
		t.Fatalf("got=%#v calls=%d", got, calls)
	}
}

func TestLooksEnglishHTML(t *testing.T) {
	if !LooksEnglishHTML("<p>This is clearly an English technology article with enough words.</p>") {
		t.Fatal("expected English")
	}
	if LooksEnglishHTML("<p>这是一篇中文新闻文章，不应该调用英文翻译接口。</p>") {
		t.Fatal("unexpected English detection")
	}
}
