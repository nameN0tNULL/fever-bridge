package translation

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestBatchCoordinatorAggregatesConcurrentRequests(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls++
		mu.Unlock()
		var req struct {
			Contents []struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"contents"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatal(err)
		}
		prompt := req.Contents[0].Parts[0].Text
		marker := "INPUT JSON:\n"
		idx := strings.Index(prompt, marker)
		if idx < 0 {
			t.Fatal("input marker missing")
		}
		var tasks []geminiTask
		if err := json.Unmarshal([]byte(prompt[idx+len(marker):]), &tasks); err != nil {
			t.Fatal(err)
		}
		translations := make([]map[string]string, 0, len(tasks))
		for _, task := range tasks {
			translations = append(translations, map[string]string{"id": task.ID, "translated": "中文 " + task.ID})
		}
		structured, _ := json.Marshal(map[string]any{"translations": translations})
		json.NewEncoder(w).Encode(map[string]any{"candidates": []any{map[string]any{"content": map[string]any{"parts": []any{map[string]any{"text": string(structured)}}}}}})
	}))
	defer ts.Close()

	g := &Gemini{APIKey: "test-key", Endpoint: ts.URL, HTTP: ts.Client()}
	b := newBatchCoordinatorForTest(g, 30*time.Millisecond)

	type result struct {
		out map[string]string
		err error
	}
	results := make(chan result, 2)
	go func() {
		out, err := b.TranslateBatchHTML(context.Background(), []BatchDocument{{ID: "a", HTML: "This is the first English document for the batch coordinator."}}, "en", "zh-CN")
		results <- result{out: out, err: err}
	}()
	go func() {
		out, err := b.TranslateBatchHTML(context.Background(), []BatchDocument{{ID: "b", HTML: "This is the second English document for the batch coordinator."}}, "en", "zh-CN")
		results <- result{out: out, err: err}
	}()

	for i := 0; i < 2; i++ {
		res := <-results
		if res.err != nil {
			t.Fatal(res.err)
		}
		if len(res.out) != 1 {
			t.Fatalf("unexpected result: %#v", res.out)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if calls != 1 {
		t.Fatalf("expected one aggregated Gemini call, got %d", calls)
	}
}
