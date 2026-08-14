package config

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
)

type Source struct {
	ID             string
	Title          string
	URL            string
	Group          string
	FullText       bool
	FullTextPlugin string
	Selector       string
	Plugin         string
	Bilingual      bool
}

type Config struct {
	Sources []Source
}

func LoadYAML(path string) (Config, error) {
	f, err := os.Open(path)
	if err != nil {
		return Config{}, err
	}
	defer f.Close()
	return ParseYAML(f)
}

// ParseYAML parses the deliberately small YAML subset used by config/sources.yaml.
// It supports a top-level "sources:" list with scalar key/value fields.
func ParseYAML(r io.Reader) (Config, error) {
	var cfg Config
	var cur *Source
	scan := bufio.NewScanner(r)
	lineNo := 0
	for scan.Scan() {
		lineNo++
		raw := strings.TrimSpace(scan.Text())
		if raw == "" || strings.HasPrefix(raw, "#") || raw == "sources:" {
			continue
		}
		if strings.HasPrefix(raw, "- ") {
			cfg.Sources = append(cfg.Sources, Source{FullText: true})
			cur = &cfg.Sources[len(cfg.Sources)-1]
			raw = strings.TrimSpace(strings.TrimPrefix(raw, "- "))
			if raw == "" {
				continue
			}
		}
		if cur == nil {
			return Config{}, fmt.Errorf("line %d: expected source list item", lineNo)
		}
		k, v, ok := strings.Cut(raw, ":")
		if !ok {
			return Config{}, fmt.Errorf("line %d: expected key: value", lineNo)
		}
		k = strings.TrimSpace(k)
		v = unquote(strings.TrimSpace(v))
		switch k {
		case "id":
			cur.ID = v
		case "title":
			cur.Title = v
		case "url":
			cur.URL = v
		case "group":
			cur.Group = v
		case "full_text":
			b, err := strconv.ParseBool(v)
			if err != nil {
				return Config{}, fmt.Errorf("line %d: full_text: %w", lineNo, err)
			}
			cur.FullText = b
		case "fulltext_plugin":
			cur.FullTextPlugin = v
		case "selector":
			cur.Selector = v
		case "plugin":
			cur.Plugin = v
		case "bilingual":
			b, err := strconv.ParseBool(v)
			if err != nil {
				return Config{}, fmt.Errorf("line %d: bilingual: %w", lineNo, err)
			}
			cur.Bilingual = b
		default:
			return Config{}, fmt.Errorf("line %d: unsupported key %q", lineNo, k)
		}
	}
	if err := scan.Err(); err != nil {
		return Config{}, err
	}
	normalize(&cfg)
	return cfg, nil
}

func normalize(cfg *Config) {
	for i := range cfg.Sources {
		if cfg.Sources[i].Title == "" {
			cfg.Sources[i].Title = cfg.Sources[i].ID
		}
		if cfg.Sources[i].Group == "" {
			cfg.Sources[i].Group = "Subscriptions"
		}
	}
}

func MarshalYAML(cfg Config) []byte {
	var b bytes.Buffer
	b.WriteString("sources:\n")
	for _, s := range cfg.Sources {
		fmt.Fprintf(&b, "  - id: %s\n", quote(s.ID))
		fmt.Fprintf(&b, "    title: %s\n", quote(s.Title))
		fmt.Fprintf(&b, "    url: %s\n", quote(s.URL))
		fmt.Fprintf(&b, "    group: %s\n", quote(s.Group))
		fmt.Fprintf(&b, "    full_text: %t\n", s.FullText)
		fmt.Fprintf(&b, "    fulltext_plugin: %s\n", quote(s.FullTextPlugin))
		fmt.Fprintf(&b, "    selector: %s\n", quote(s.Selector))
		fmt.Fprintf(&b, "    plugin: %s\n", quote(s.Plugin))
		fmt.Fprintf(&b, "    bilingual: %t\n", s.Bilingual)
	}
	return b.Bytes()
}

func quote(s string) string { return strconv.Quote(s) }

func unquote(s string) string {
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		if v, err := strconv.Unquote(s); err == nil {
			return v
		}
	}
	if len(s) >= 2 && s[0] == '\'' && s[len(s)-1] == '\'' {
		return s[1 : len(s)-1]
	}
	return s
}
