package translation

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type failingTranslator struct{}

func (failingTranslator) TranslateHTML(context.Context, string, string, string) (string, error) {
	return "", io.ErrUnexpectedEOF
}

func TestChainFallsBack(t *testing.T) {
	chain := Chain{failingTranslator{}, Noop{}}
	got, err := chain.TranslateHTML(context.Background(), "hello", "en", "zh-CN")
	if err != nil {
		t.Fatal(err)
	}
	if got != "hello" {
		t.Fatalf("got %q", got)
	}
}

func TestAzureTranslateHTML(t *testing.T) {
	var calls int
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Header.Get("Ocp-Apim-Subscription-Key") != "test-key" {
			t.Fatalf("missing subscription key")
		}
		if r.Header.Get("Ocp-Apim-Subscription-Region") != "test-region" {
			t.Fatalf("missing subscription region")
		}
		if got := r.URL.Query().Get("from"); got != "en" {
			t.Fatalf("from=%q", got)
		}
		if got := r.URL.Query().Get("to"); got != "zh-Hans" {
			t.Fatalf("to=%q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `[{"translations":[{"text":"这是中文译文。","to":"zh-Hans"}]}]`)
	}))
	defer ts.Close()

	tr := &Azure{Endpoint: ts.URL, Key: "test-key", Region: "test-region", HTTP: ts.Client()}
	input := `<article><h1>Title</h1><p>` + strings.Repeat("English article text. ", 260) + `</p></article>`
	got, err := tr.TranslateHTML(context.Background(), input, "en", "zh-CN")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "这是中文译文") {
		t.Fatalf("translation missing: %q", got)
	}
	if calls < 2 {
		t.Fatalf("expected long input to be split, calls=%d", calls)
	}

	_, err = tr.TranslateHTML(context.Background(), input, "en", "zh-CN")
	if err != nil {
		t.Fatal(err)
	}
	if calls < 2 {
		t.Fatalf("unexpected call count %d", calls)
	}
}

func TestHTMLToPlainText(t *testing.T) {
	got := htmlToPlainText(`<article><h1>Hello &amp; world</h1><script>bad()</script><p>First</p><p>Second</p></article>`)
	if strings.Contains(got, "bad()") {
		t.Fatalf("script leaked: %q", got)
	}
	if !strings.Contains(got, "Hello & world") || !strings.Contains(got, "First") || !strings.Contains(got, "Second") {
		t.Fatalf("unexpected text: %q", got)
	}
}
