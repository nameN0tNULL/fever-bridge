package zaobaorealtime

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/nameN0tNULL/fever-bridge/internal/config"
)

type fakeFetcher map[string]string

func (f fakeFetcher) Get(_ context.Context, u string) ([]byte, string, error) {
	if body, ok := f[u]; ok {
		return []byte(body), u, nil
	}
	return nil, "", fmt.Errorf("unexpected fetch %s", u)
}

func TestLoadMetadataOnly(t *testing.T) {
	list := `<html><body>
<a class="article-link" href="/realtime/china/story20260813-1234567"><span>第一条新闻</span></a>
<a class="article-link" href="https://www.zaobao.com.sg/realtime/china/story20260812-7654321">第二条新闻</a>
<a href="/realtime/world/story20260813-9999999">不应出现</a>
</body></html>`
	f := fakeFetcher{defaultBase + "/realtime/china/": list}
	p, err := (plugin{}).Load(context.Background(), config.Source{ID: "zaobao", Title: "Zaobao", URL: "https://rsshub.app/zaobao/realtime/china"}, f)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Items) != 2 {
		t.Fatalf("got %d items", len(p.Items))
	}
	if !strings.Contains(p.Items[0].Content+p.Items[1].Content, "在联合早报阅读") {
		t.Fatalf("metadata content missing: %#v", p.Items)
	}
}

func TestLoadFullText(t *testing.T) {
	listURL := defaultBase + "/realtime/china/"
	articleURL := defaultBase + "/realtime/china/story20260813-1234567"
	list := `<a href="/realtime/china/story20260813-1234567">列表标题</a>`
	article := `<html><head><script type="application/ld+json">{
"@type":"NewsArticle","headline":"正文标题","datePublished":"2026-08-13T10:30:00+08:00"
}</script></head><body><div class="articleBody"><p>第一段正文。这里是一段用于测试全文抽取的新闻内容，包含足够多的有效中文文字，用来模拟真实新闻文章而不是只有几个字的占位片段。</p><div><p>第二段正文。正文继续描述事件背景、时间、地点、相关人物以及后续影响，确保提取器能够识别这是主要文章区域而不是导航或推荐链接。</p></div></div><footer>不要这个</footer></body></html>`
	f := fakeFetcher{listURL: list, articleURL: article}
	p, err := (plugin{}).Load(context.Background(), config.Source{ID: "zaobao", Title: "Zaobao", URL: listURL, FullText: true}, f)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Items) != 1 {
		t.Fatalf("got %d items", len(p.Items))
	}
	it := p.Items[0]
	if it.Title != "正文标题" {
		t.Fatalf("title=%q", it.Title)
	}
	if !strings.Contains(it.Content, "第一段正文") || !strings.Contains(it.Content, "第二段正文") {
		t.Fatalf("content=%q", it.Content)
	}
	if strings.Contains(it.Content, "不要这个") {
		t.Fatalf("footer leaked into content=%q", it.Content)
	}
	if got := it.Published.Format("2006-01-02T15:04:05Z07:00"); got != "2026-08-13T02:30:00Z" {
		t.Fatalf("published=%s", got)
	}
}

func TestSectionFromSource(t *testing.T) {
	cases := map[string]string{
		"https://rsshub.app/zaobao/realtime/world": "world",
		"https://www.zaobao.com.sg/realtime/finance/": "finance",
		"https://example.com/anything": "china",
	}
	for in, want := range cases {
		if got := sectionFromSource(in); got != want {
			t.Fatalf("sectionFromSource(%q)=%q want %q", in, got, want)
		}
	}
}
