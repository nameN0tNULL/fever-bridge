# fever-bridge

A small, private, database-free RSS + Fever API bridge designed for a free Render Web Service.

Deployment URL: use the HTTPS address assigned to your own Render service.

## Current features

- No article database. Upstream/feed/article bodies and translation jobs are kept only in process memory.
- Private Fever API using the Fever MD5 API-key convention.
- Private RSS endpoints protected by a long opaque token.
- Password-protected admin UI with feed discovery and source CRUD.
- Admin configuration persisted to `config/sources.yaml` through the GitHub Contents API.
- RSS 2.0 and Atom parsing using the Go standard library.
- Best-effort generic full-text extraction for sources where you are allowed to fetch the article page.
- Source plugin registry for site/provider-specific adapters.
- Reuters Radar plugin using free GDELT discovery with Google News RSS fallback. It publishes discovery metadata and source links, not mirrored Reuters article bodies.
- Asynchronous Chinese/English processing for sources with `bilingual: true`.
- Gemini standard `generateContent` API as the primary batch translator when `GEMINI_API_KEY` is configured.
- A two-second in-memory aggregation window that can combine simultaneous source translation jobs before Gemini calls are issued.
- Automatic long-article chunking and structured JSON translation responses.
- Optional Cloudflare Workers AI and Azure Translator providers as translation fallbacks.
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
    bilingual: true
```

For a normal source with `full_text: true` and `bilingual: true`, FeverBridge fetches the feed, fetches article pages in parallel, detects obvious English content locally, and sends the eligible article texts to the asynchronous translation pipeline.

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

For `reuters-radar`, the `url` is the canonical site URL. The plugin does not scrape Reuters public article bodies. Only the radar metadata is eligible for translation.

## Asynchronous full-text + translation jobs

Bilingual sources are intentionally not translated inside the client HTTP request.

On the first request for a bilingual private RSS source:

1. FeverBridge starts one in-memory source job if one is not already running.
2. It fetches the source and any permitted full-text article pages.
3. Eligible English articles are queued for translation.
4. The HTTP request immediately returns a valid RSS 2.0 feed whose item says `FeverBridge 正在加工`.
5. The processing response includes `Retry-After: 15` and `Cache-Control: no-store`.
6. Repeated requests while the same job is running do not start duplicate jobs.
7. When processing finishes, the same RSS URL returns the normal full-text Chinese/English feed.

Fever clients have no standard processing state. While a bilingual source is still processing, `?items` temporarily omits that source and continues returning ready items from other feeds. Once the job is ready, its items appear normally.

Successful processed sources are kept in memory for ten minutes. When a ready result becomes stale, FeverBridge continues serving that last ready result while refreshing it in the background. A Render process restart simply clears the jobs/cache; no article body is persisted.

### Gemini batching

FeverBridge uses the standard Gemini `generateContent` API rather than Google's separate Batch API.

Within one source job:

- HTML is converted to readable text for translation while the original English HTML stays local for the English half of the final item.
- Long articles are split into bounded chunks.
- Chunks are packed into bounded Gemini requests so one huge source cannot rely on a single oversized model response.
- Gemini is asked for structured JSON containing exact document/chunk IDs and translated text.
- Missing results can fall back to the configured legacy providers.

Across sources, jobs that reach the translation stage inside a two-second window are merged into one logical Gemini batch before size-based request packing. The merged IDs are namespaced internally and results are routed back to the correct source.

No temporary article file is uploaded or written to disk. The JSON batch exists only in memory and in the Gemini API request.

## Translation provider order

The current order is:

```text
Gemini standard API
  -> Cloudflare translation webhook
  -> Azure Translator (when configured)
```

Only missing/failed Gemini documents are sent to fallback providers.

Gemini configuration:

```text
GEMINI_API_KEY=<Google AI Studio API key>
GEMINI_MODEL=gemini-2.5-flash-lite
```

`GEMINI_MODEL` is optional; `gemini-2.5-flash-lite` is the default.

Cloudflare fallback configuration:

```text
TRANSLATION_WEBHOOK_URL=https://...
TRANSLATION_WEBHOOK_TOKEN=<secret>
```

Azure fallback configuration:

```text
AZURE_TRANSLATOR_KEY=<secret>
AZURE_TRANSLATOR_REGION=<resource region>
AZURE_TRANSLATOR_ENDPOINT=https://api.cognitive.microsofttranslator.com
```

If Gemini is unavailable or rate-limited, FeverBridge can continue through the fallback chain. If every configured provider fails, a first-time job stays unavailable and is retried rather than publishing a partially translated source. If an older successful result exists, it remains visible while refresh attempts continue.

The Cloudflare Worker implementation is in:

```text
deploy/cloudflare-translator/
```

Its deployment instructions are in `deploy/cloudflare-translator/README.md`.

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

For Gemini batch translation add:

```text
GEMINI_API_KEY=<Google AI Studio API key>
GEMINI_MODEL=gemini-2.5-flash-lite
```

Never commit the API key. Put it only in Render Environment.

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
- recognize supported source-specific plugins;
- add, edit, and delete sources when GitHub persistence is configured;
- configure full-text and bilingual behavior per source.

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

## Local run

```bash
export ADMIN_PASSWORD='change-me-admin'
export FEVER_PASSWORD='change-me-fever'
export RSS_TOKEN='replace-with-a-random-token-at-least-24-chars'
# Optional:
# export GEMINI_API_KEY='set-locally-without-committing-it'
go run ./cmd/server
```

Then open `http://localhost:8080/admin/`.

## Security and privacy notes

- Keep Render HTTPS enabled.
- Never commit passwords, RSS tokens, GitHub tokens, Gemini API keys, Azure keys, or translation webhook tokens.
- Public `/healthz` reports only status. Sign in to `/admin/` for private database and refresh statistics.
- See [security guidance](SECURITY.md) for token handling and public deployment precautions.
- The upstream fetcher refuses private/link-local/loopback destinations, including redirects.
- Plugin sources do not implicitly fall back to scraping arbitrary public article URLs for full text.
- Reuters Radar never fetches Reuters public article bodies.
- Generic HTML extraction remains deliberately lightweight; this is not a browser/Chromium scraper.
- Article bodies, completed processed feeds, and job state are memory-only and disappear when the process restarts.
- Translation content is sent to the configured external translation provider. Review that provider's current data-use terms before enabling it for non-public or sensitive content.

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
GEMINI_API_KEY               # primary asynchronous bilingual translation
TRANSLATION_WEBHOOK_URL      # Cloudflare fallback
TRANSLATION_WEBHOOK_TOKEN    # Cloudflare fallback auth
AZURE_TRANSLATOR_KEY         # Azure fallback
AZURE_TRANSLATOR_REGION      # Azure fallback region
AZURE_TRANSLATOR_ENDPOINT    # Azure fallback endpoint
```

## Next milestones

1. Durable compact Fever read/saved state without storing article bodies.
2. OPML import/export.
3. Stronger generic HTML sanitization and custom extraction rules.
4. More provider/site plugins under `internal/sourceplugins/`.
