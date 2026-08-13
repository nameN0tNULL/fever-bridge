# fever-bridge

A tiny, private, database-free RSS + Fever API bridge designed for Render's free web service.

## v0.1 features

- No database; upstream/feed/article bodies are cached only in memory for 5 minutes.
- Private Fever API using the Fever MD5 API key convention.
- Private full-text RSS endpoints using a long per-deployment token.
- Password-protected admin page with URL probing and configured-source inspection.
- RSS 2.0 and Atom parsing using only the Go standard library.
- Best-effort full-text extraction from `<article>`, `<main>`, then `<body>`.
- SSRF protection: non-HTTP schemes and private/reserved destinations are blocked.
- Deterministic feed/item IDs so server restarts do not renumber normal dated entries.
- Render Blueprint and GitHub Actions CI included.

> v0.1 intentionally does **not** persist read/starred state yet. It also does not run JavaScript or Chromium. Those are later milestones.

## Configure sources

Edit `config/sources.yaml`:

```yaml
sources:
  - id: my-blog
    title: My Blog
    url: https://example.com/feed.xml
    group: Blogs
    full_text: true
    selector: ""
```

The v0.1 YAML reader intentionally supports only these scalar fields: `id`, `title`, `url`, `group`, `full_text`, and `selector`.

## Required environment variables

Set these in Render, **not** in GitHub:

```text
ADMIN_USERNAME=admin
ADMIN_PASSWORD=<strong password>
FEVER_USERNAME=rss
FEVER_PASSWORD=<different strong password>
RSS_TOKEN=<random string at least 24 chars>
```

`PORT` is supplied by Render. `CONFIG_PATH` defaults to `config/sources.yaml`.

## Fever client

Server URL:

```text
https://YOUR-SERVICE.onrender.com/fever/
```

Use the configured `FEVER_USERNAME` and `FEVER_PASSWORD`. Fever clients derive:

```text
api_key = md5(username + ":" + password)
```

Implemented in v0.1: `feeds`, `groups`, `items`, `since_id`, `max_id`, `with_ids`, `unread_item_ids`, and `saved_item_ids` (the last two currently return empty state).

## Private RSS URL

For a source whose `id` is `my-blog`:

```text
https://YOUR-SERVICE.onrender.com/rss/<RSS_TOKEN>/my-blog.xml
```

An invalid token returns `404` rather than identifying a private feed endpoint.

## Admin

Open:

```text
https://YOUR-SERVICE.onrender.com/admin/
```

Your browser will prompt for HTTP Basic credentials using `ADMIN_USERNAME` and `ADMIN_PASSWORD`.

The v0.1 admin can inspect configured sources and probe an upstream URL. Add/edit/delete persistence back to GitHub is the next milestone.

## Local run

```bash
export ADMIN_PASSWORD='change-me-admin'
export FEVER_PASSWORD='change-me-fever'
export RSS_TOKEN='replace-with-a-random-token-at-least-24-chars'
go run ./cmd/server
```

Then open `http://localhost:8080/admin/`.

## Security notes

- Keep Render HTTPS enabled; Fever's compatibility authentication is not a modern password protocol.
- Never commit secrets.
- The fetcher resolves hosts itself and refuses private/link-local/loopback destinations, including after redirects.
- Article HTML is only heuristically sanitized in v0.1. Do not treat it as a general-purpose HTML security library.

## Render deployment

Create a new Render Blueprint from this GitHub repository. `render.yaml` defines the free Go web service and asks Render for the three secret values.

Required secret values:

```text
ADMIN_PASSWORD
FEVER_PASSWORD
RSS_TOKEN
```

`ADMIN_USERNAME` defaults to `admin`, and `FEVER_USERNAME` defaults to `rss` in the Blueprint.

## Next milestones

1. Admin add/edit/delete sources with persistence back to GitHub.
2. RSS/HTML feed autodiscovery and custom extraction rules.
3. Short-lived sync snapshots for fully compatible Fever pagination.
4. Compact read/saved state persisted separately from article bodies.
5. OPML import/export and stronger HTML sanitization.
