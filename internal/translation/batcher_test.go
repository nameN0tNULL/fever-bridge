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

func decodeTasks(t *testing.T, r *http.Request) []geminiTask {
	t.Helper()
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
	return tasks
}

func writeTranslations(t *testing.T, w http.ResponseWriter, tasks []geminiTask) {
	t.Helper()
	translations := make([]map[string]string, 0, len(tasks))
	for _, task := range tasks {
		translations = append(translations, map[string]string{"id": task.ID, "translated": "中文 " + task.ID})
	}
	structured, _ := json.Marshal(map[string]any{"translations": translations})
	if err := json.NewEncoder(w).Encode(map[string]any{"candidates": []any{map[string]any{"content": map[string]any{"parts": []any{map[string]any{"text": string(structured)}}}}}}); err != nil {
		t.Fatal(err)
	}
}

func TestBatchCoordinatorCollectsBurstButCompletesSourcesIndependently(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls++
		mu.Unlock()
		writeTranslations(t, w, decodeTasks(t, r))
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
	if calls != 2 {
		t.Fatalf("expected one independent Gemini call per source, got %d", calls)
	}
}

func TestBatchCoordinatorFastSourceDoesNotWaitForSlowSource(t *testing.T) {
	slowStarted := make(chan struct{})
	releaseSlow := make(chan struct{})
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tasks := decodeTasks(t, r)
		isSlow := false
		for _, task := range tasks {
			if strings.Contains(task.Text, "SLOW-SOURCE") {
				isSlow = true
				break
			}
		}
		if isSlow {
			select {
			case <-slowStarted:
			default:
				close(slowStarted)
			}
			<-releaseSlow
		}
		writeTranslations(t, w, tasks)
	}))
	defer ts.Close()

	g := &Gemini{APIKey: "test-key", Endpoint: ts.URL, HTTP: ts.Client()}
	b := newBatchCoordinatorForTest(g, 20*time.Millisecond)

	type result struct {
		name string
		err  error
	}
	results := make(chan result, 2)
	go func() {
		_, err := b.TranslateBatchHTML(context.Background(), []BatchDocument{{ID: "slow", HTML: "SLOW-SOURCE English text that deliberately blocks in the fake Gemini server."}}, "en", "zh-CN")
		results <- result{name: "slow", err: err}
	}()
	go func() {
		_, err := b.TranslateBatchHTML(context.Background(), []BatchDocument{{ID: "fast", HTML: "FAST-SOURCE English text should complete independently of the slow source."}}, "en", "zh-CN")
		results <- result{name: "fast", err: err}
	}()

	select {
	case <-slowStarted:
	case <-time.After(time.Second):
		t.Fatal("slow request never reached fake Gemini server")
	}

	select {
	case res := <-results:
		if res.err != nil {
			t.Fatal(res.err)
		}
		if res.name != "fast" {
			t.Fatalf("slow source completed before release; got %q", res.name)
		}
	case <-time.After(time.Second):
		t.Fatal("fast source was head-of-line blocked by slow source")
	}

	close(releaseSlow)
	select {
	case res := <-results:
		if res.err != nil {
			t.Fatal(res.err)
		}
		if res.name != "slow" {
			t.Fatalf("expected slow completion, got %q", res.name)
		}
	case <-time.After(time.Second):
		t.Fatal("slow source did not finish after release")
	}
}
