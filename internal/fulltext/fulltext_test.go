package fulltext

import (
	"strings"
	"testing"
)

func TestMorssLiteExtractsAndSanitizes(t *testing.T) {
	article := strings.Repeat("FeverBridge keeps the useful article sentence while removing navigation and unrelated chrome. ", 12)
	raw := []byte(`<html><head><script>alert(1)</script></head><body>
	<nav>` + strings.Repeat(`<a href="/menu">menu item</a>`, 20) + `</nav>
	<div class="layout"><article id="story" class="post-content" onclick="evil()">
	<h1>Useful headline</h1><p>` + article + `</p>
	<p><a href="/details">Read supporting details</a> and keep this paragraph with the story.</p>
	<img data-src="/image.jpg" onerror="evil()" alt="story image">
	</article><aside class="sidebar">Sidebar should disappear.</aside></div>
	</body></html>`)

	out := Extract(raw, "https://example.com/news/item")
	if out == "" {
		t.Fatal("expected article output")
	}
	for _, forbidden := range []string{"alert(1)", "onclick=", "onerror=", `class=`, `id=`, "Sidebar should disappear"} {
		if strings.Contains(out, forbidden) {
			t.Fatalf("output contains %q: %s", forbidden, out)
		}
	}
	if !strings.Contains(out, "Useful headline") || !strings.Contains(out, "FeverBridge keeps") {
		t.Fatalf("article text missing: %s", out)
	}
	if !strings.Contains(out, `href="https://example.com/details"`) {
		t.Fatalf("relative href was not absolutized: %s", out)
	}
	if !strings.Contains(out, `src="https://example.com/image.jpg"`) {
		t.Fatalf("lazy image src was not promoted/absolutized: %s", out)
	}
}

func TestMorssLiteSimpleSelector(t *testing.T) {
	wanted := strings.Repeat("Selected article content has enough words for the extractor to accept this explicit target. ", 10)
	other := strings.Repeat("Another large region exists on the same page but should not be selected by the override. ", 14)
	raw := []byte(`<html><body><main><section id="other"><p>` + other + `</p></section><div id="wanted"><p>` + wanted + `</p></div></main></body></html>`)

	out, err := ExtractWith(MorssLitePlugin, raw, "https://example.com/a", "#wanted")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Selected article content") {
		t.Fatalf("selected content missing: %s", out)
	}
	if strings.Contains(out, "Another large region") {
		t.Fatalf("selector leaked other content: %s", out)
	}
}

func TestMorssLiteSupportsCJKContent(t *testing.T) {
	body := strings.Repeat("这是用于测试正文识别的中文内容，包含足够多的有效文字并且不是导航链接。", 8)
	raw := []byte(`<html><body><article class="article-content"><p>` + body + `</p></article></body></html>`)
	out := Extract(raw, "https://example.com/zh")
	if out == "" || !strings.Contains(out, "中文内容") {
		t.Fatalf("expected CJK article output, got %q", out)
	}
}

func TestMorssLiteRejectsLinkFarm(t *testing.T) {
	raw := []byte(`<html><body><div class="menu">` + strings.Repeat(`<a href="/x">navigation destination words</a>`, 80) + `</div></body></html>`)
	if out := Extract(raw, "https://example.com/"); out != "" {
		t.Fatalf("expected link-heavy page rejection, got %s", out)
	}
}

func TestFullTextPluginRegistry(t *testing.T) {
	if got := DefaultPluginID(); got == "" {
		t.Fatal("default full-text plugin is empty")
	}
	plugins := IDs()
	found := false
	for _, id := range plugins {
		if id == MorssLitePlugin {
			found = true
		}
	}
	if !found {
		t.Fatalf("%s not registered: %v", MorssLitePlugin, plugins)
	}
}
