package config

import (
	"strings"
	"testing"
)

func TestFullTextPluginYAMLRoundTrip(t *testing.T) {
	input := `sources:
  - id: "example"
    title: "Example"
    url: "https://example.com/feed.xml"
    group: "Subscriptions"
    full_text: true
    fulltext_plugin: "morss-lite"
    selector: ".article-body"
    plugin: ""
    bilingual: false
`
	cfg, err := ParseYAML(strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Sources) != 1 {
		t.Fatalf("sources=%d, want 1", len(cfg.Sources))
	}
	src := cfg.Sources[0]
	if !src.FullText || src.FullTextPlugin != "morss-lite" || src.Selector != ".article-body" {
		t.Fatalf("source=%#v", src)
	}

	roundTrip, err := ParseYAML(strings.NewReader(string(MarshalYAML(cfg))))
	if err != nil {
		t.Fatal(err)
	}
	got := roundTrip.Sources[0]
	if got.FullTextPlugin != "morss-lite" || got.Selector != ".article-body" || !got.FullText {
		t.Fatalf("round trip source=%#v", got)
	}
}
