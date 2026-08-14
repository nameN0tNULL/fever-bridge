# Full-text extraction plugins

FeverBridge full-text extraction is plugin-based. The default extractor is `morss-lite`.

`morss-lite` is an independent Go implementation inspired by the article-selection ideas in pictuga/morss: semantic and class/id hints, text-weight scoring, link-density penalties, score propagation to ancestors, common-ancestor selection, and aggressive output sanitization. The implementation is not a port or copy of morss source code; morss is licensed AGPL-3.0-or-later.

## Why this replaced the regex extractor

The old extractor selected the first `<article>`, `<main>`, or `<body>` block with regular expressions. That was fast, but it frequently included navigation, related stories, widgets, and malformed HTML.

The new extractor parses HTML into a DOM and then:

1. measures visible text, links, images, and subtree size in one post-order pass;
2. scores semantic tags and positive/negative class/id hints;
3. penalizes link-heavy regions;
4. propagates positive scores to nearby ancestors;
5. chooses the strongest candidate, optionally using a nearby common ancestor;
6. removes scripts, forms, navigation, sidebars, dangerous URL schemes, event handlers, style/class/id attributes, and link-heavy junk;
7. converts relative `href`/`src` values to absolute URLs;
8. rejects candidates that still contain too little non-link text.

The text metric is Unicode-aware, so CJK pages are not penalized for lacking spaces.

## Plugin API

Extractors implement:

```go
type Extractor interface {
    ID() string
    Extract(raw []byte, pageURL, selector string) (string, error)
}
```

Register an extractor with `fulltext.Register(...)`.

The compatibility entry point remains:

```go
fulltext.Extract(raw, pageURL)
```

so existing generic RSS, YC News, and TechCrunch code automatically use the new default implementation.

The active plugin can be changed globally with:

```text
FULLTEXT_PLUGIN=morss-lite
```

If unset, `morss-lite` is used.

## Selector support

The plugin API accepts a lightweight selector override for future source-specific use. The built-in implementation supports:

- `#id`
- `.class`
- `tag`
- `tag.class`
- `[attr=value]`
- `tag[attr=value]`

If the selector is unsupported, missing, or produces an implausible candidate, extraction falls back to automatic scoring.

## Security and output limits

The extractor strips dangerous executable/embed elements, does not preserve arbitrary attributes, rejects `javascript:`, `vbscript:`, and `data:` URLs, and removes link-dense regions. It does not execute JavaScript or use a browser engine.
