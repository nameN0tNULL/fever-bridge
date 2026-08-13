# fever-bridge

A small, private, database-free RSS + Fever API bridge designed for a free Render Web Service.

Current production test instance: `https://fever-bridge.onrender.com`.

## Current features

- No article database. Upstream/feed/article bodies are kept only in short-lived process memory.
- Private Fever API using the Fever MD5 API-key convention.
- Private RSS endpoints protected by a long opaque token.
- Password-protected admin UI with feed discovery and source CRUD.
- Admin configuration persisted to `config/sources.yaml` through the GitHub Contents API.
- RSS 2.0 and Atom parsing using the Go standard library.
- Best-effort generic full-text extraction for sources where you are allowed to fetch the article page.
- Source plugin registry for site/provider-specific adapters.
- Reuters Radar plugin using free GDELT discovery with Google News RSS fallback. It publishes discovery metadata and source links, not mirrored Reuters article bodies.
- Optional bilingual Chinese/English rendering through a translation webhook.
- A ready-to-deploy free Cloudflare Workers AI translator under `deploy/cloudflare-translator/`.
- SSRF protection for upstream requests.
- Deterministic feed/item IDs.
- GitHub Actions unit/build tests plus real Render smoke tests.

> Read/starred Fever state is not durable yet. That remains a later milestone.

## Source configuration

`config/sources.yaml` supports:

```yaml
sources:
  - id: "my-blog"
    title: "My Blog"
    url: "https://example.com/feed.xml"
    group: "Blogs"
    full_text: true
    selector: ""
    plugin: ""
    bilingual: false
```

A plugin source can use the same shape:

```yaml
  - id: "reuters-china"
    title: "Reuters China / 路透中国"
    url: "https://www.reuters.com/world/china/"
    group: "News"
    full_text: false
    selector: ""
    plugin: "reuters-radar"
    bilingual: true
```

For `reuters-radar`, the `url` is the canonical site URL. The plugin does not scrape that page for article bodies.

## Reuters Radar

The free Reuters Radar plugin lives at `internal/sourceplugins/reutersradar/`.

It requests GDELT DOC 2.0 and Google News RSS in parallel, filters for Reuters/China-related discoveries, merges duplicate headlines, prefers direct Reuters URLs from GDELT when available, and exposes the newest 30 items through Fever and RSS.

Each item contains discovery metadata, the English headline, timestamp, and a link to the source. It does not republish Reuters article text.

Private RSS URL:

```text
https://YOUR-SERVICE.onrender.com/rss/<RSS_TOKEN>/reuters-china.xml
```

## Required Render environment variables

```text
ADMIN_USERNAME=admin
ADMIN_PASSWORD=<strong password>
FEVER_USERNAME=rss
FEVER_PASSWORD=<different strong password>
RSS_TOKEN=<random string at least 24 chars>
```

`PORT` is supplied by Render. `CONFIG_PATH` defaults to `config/sources.yaml`.

## GitHub-backed admin persistence

To make the admin UI writable, create a fine-grained GitHub token restricted to this repository with **Contents: Read and write** permission, then add it only to Render:

```text
GITHUB_REPOSITORY=nameN0tNULL/fever-bridge
GITHUB_BRANCH=main
GITHUB_CONFIG_PATH=config/sources.yaml
GITHUB_TOKEN=<fine-grained token>
```

Do not commit `GITHUB_TOKEN`.

On startup FeverBridge tries to load the latest config from GitHub. If GitHub configuration is unavailable, it falls back to the copy deployed with the application. Admin create/update/delete writes `config/sources.yaml`; that GitHub commit then causes Render's normal auto-deploy to load the new configuration.

## Admin

Open:

```text
https://YOUR-SERVICE.onrender.com/admin/
```

The browser prompts for `ADMIN_USERNAME` / `ADMIN_PASSWORD` through HTTP Basic Auth.

The admin UI can:

- list configured sources;
- probe a website and discover RSS/Atom `<link rel="alternate">` feeds;
- recognize the Reuters China URL and suggest the free `reuters-radar` plugin;
- add, edit, and delete sources when GitHub persistence is configured;
- show whether an optional bilingual translation webhook is configured.

## Fever client

Server URL:

```text
https://YOUR-SERVICE.onrender.com/fever/
```

Use the configured `FEVER_USERNAME` and `FEVER_PASSWORD`. Fever clients derive:

```text
api_key = md5(username + ":" + password)
```

Currently implemented: `feeds`, `groups`, `items`, `since_id`, `max_id`, `with_ids`, `unread_item_ids`, and `saved_item_ids`. The last two currently return empty state.

## Private RSS

For source `my-blog`:

```text
https://YOUR-SERVICE.onrender.com/rss/<RSS_TOKEN>/my-blog.xml
```

Invalid tokens return `404`.

## Optional free Chinese/English translation

FeverBridge accepts an optional translation webhook:

```text
TRANSLATION_WEBHOOK_URL=https://...
TRANSLATION_WEBHOOK_TOKEN=<secret>
```

The repository includes a Cloudflare Workers AI implementation in:

```text
deploy/cloudflare-translator/
```

Deployment instructions are in `deploy/cloudflare-translator/README.md`.

The Worker uses `@cf/meta/m2m100-1.2b`. FeverBridge caches successful translations in memory for 12 hours. If the translation service is absent or a translation fails, the feed safely falls back to the original English content.

## Local run

```bash
export ADMIN_PASSWORD='change-me-admin'
export FEVER_PASSWORD='change-me-fever'
export RSS_TOKEN='replace-with-a-random-token-at-least-24-chars'
go run ./cmd/server
```

Then open `http://localhost:8080/admin/`.

## Security notes

- Keep Render HTTPS enabled.
- Never commit passwords, RSS tokens, GitHub tokens, or translation webhook tokens.
- The upstream fetcher refuses private/link-local/loopback destinations, including redirects.
- Plugin sources do not implicitly fall back to scraping their public article URLs for full text.
- Generic HTML extraction remains deliberately lightweight; this is not a browser/Chromium scraper.

## Render deployment

Create or sync a Render Blueprint from this repository. `render.yaml` defines the free Go Web Service.

Core secrets:

```text
ADMIN_PASSWORD
FEVER_PASSWORD
RSS_TOKEN
```

Optional secrets/features:

```text
GITHUB_TOKEN                 # writable admin persistence
TRANSLATION_WEBHOOK_URL      # bilingual translation
TRANSLATION_WEBHOOK_TOKEN    # bilingual translation auth
```

## Next milestones

1. Durable compact Fever read/saved state without storing article bodies.
2. OPML import/export.
3. Stronger generic HTML sanitization and custom extraction rules.
4. More provider/site plugins under `internal/sourceplugins/`.
