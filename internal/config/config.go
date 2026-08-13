package config

import (
	"bufio"
	"fmt"
	"os"
	"strconv"
	"strings"
)

type Source struct {
	ID       string
	Title    string
	URL      string
	Group    string
	FullText bool
	Selector string
}

type Config struct {
	Sources []Source
}

// LoadYAML parses the deliberately small YAML subset used by config/sources.yaml.
// It supports a top-level "sources:" list with scalar key/value fields.
func LoadYAML(path string) (Config, error) {
	f, err := os.Open(path)
	if err != nil {
		return Config{}, err
	}
	defer f.Close()

	var cfg Config
	var cur *Source
	scan := bufio.NewScanner(f)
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
		case "selector":
			cur.Selector = v
		default:
			return Config{}, fmt.Errorf("line %d: unsupported key %q", lineNo, k)
		}
	}
	if err := scan.Err(); err != nil {
		return Config{}, err
	}
	for i, s := range cfg.Sources {
		if s.ID == "" || s.URL == "" {
			return Config{}, fmt.Errorf("source %d requires id and url", i+1)
		}
		if s.Title == "" {
			cfg.Sources[i].Title = s.ID
		}
		if s.Group == "" {
			cfg.Sources[i].Group = "Subscriptions"
		}
	}
	return cfg, nil
}

func unquote(s string) string {
	if len(s) >= 2 && ((s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'')) {
		return s[1 : len(s)-1]
	}
	return s
}
