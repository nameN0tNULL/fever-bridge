# PostgreSQL persistence

FeverBridge can use PostgreSQL as its authoritative persistence layer by setting `DATABASE_URL`.
The design is intentionally optimized for a small free database (for example a 1 GB service): PostgreSQL stores configuration and lightweight state only. Article bodies and translated text remain in Render memory.

## Secret configuration

Set only the PostgreSQL connection URI in Render:

```text
DATABASE_URL=postgresql://USER:PASSWORD@HOST:PORT/DATABASE?sslmode=require
```

Use the exact connection URI supplied by the PostgreSQL provider when possible.
Do not commit it to GitHub and do not paste it into issues or chat.

An Aiven API token is **not** required by FeverBridge. The application talks directly to PostgreSQL through `DATABASE_URL`; it does not call the Aiven management API.

## Authoritative configuration

Startup order:

1. Load deployed/GitHub `config/sources.yaml` as a migration seed.
2. If `DATABASE_URL` is absent, continue using the existing GitHub persistence fallback.
3. If `DATABASE_URL` is present, connect to PostgreSQL and create/migrate the schema.
4. If the `sources` table is empty, seed it once from the current YAML/GitHub configuration.
5. From then on PostgreSQL is authoritative. Admin add/edit/delete writes directly to PostgreSQL and becomes visible immediately without a config redeploy.

## Tables

### `sources`

Stores one row per configured feed.

Persistent fields include:

- source ID
- title
- feed/site URL
- group
- `full_text`
- selector
- plugin ID
- `bilingual`
- enabled/created/updated timestamps

Text columns have explicit length limits. No feed XML or article content is stored.

### `source_state`

Stores the latest source-level processing state:

- `idle / processing / ready / failed`
- final site URL
- last start/success/failure timestamps
- retry time
- last error (truncated to 1000 characters)
- latest item count

`ready` means the most recent processing run succeeded. It does **not** mean the processed article body is persisted. After a Render restart, the first request rebuilds full text/translation into memory.

### `feed_items`

A bounded lightweight article index. It stores only:

- `source_id`
- stable `item_id`
- stable `feed_id`
- article URL
- title
- publication time
- SHA-256 content hash
- processed content byte count
- full-text state
- translation state
- first/last seen timestamps

It intentionally does **not** store:

- article HTML or plain text
- translated text
- original RSS/Atom XML
- GUID text
- author text
- images
- attachments
- model prompts/responses
- binary large objects

Retention policy:

- non-saved metadata: maximum 14 days
- non-saved metadata: maximum 120 rows per source
- saved Fever items are exempt from metadata pruning

Both limits are enforced during processing and again at application startup.

### `item_state`

Reserved for persistent Fever read/save state:

- `source_id`
- `item_id`
- `is_read`
- `is_saved`
- update timestamp

Non-saved state older than 90 days is pruned. Saved state is retained until explicitly unsaved/deleted.

## Memory vs PostgreSQL

```text
PostgreSQL
├─ source configuration
├─ source processing status
├─ bounded article identity/index metadata
└─ Fever read/saved flags

Render memory
├─ fetched RSS/XML cache
├─ full article HTML
├─ Gemini translation input/output
└─ final bilingual RSS/Fever content
```

This keeps the database small while still preserving the state that matters across Render restarts.

## Connection pool

FeverBridge intentionally keeps the PostgreSQL pool small:

```text
max open connections: 4
max idle connections: 2
idle lifetime: 5 minutes
connection lifetime: 30 minutes
```

## Storage observability

At startup FeverBridge logs a compact line similar to:

```text
database storage bytes=... sources=... feed_items=... item_states=...
```

The byte count comes from PostgreSQL `pg_database_size(current_database())`, so database growth can be monitored from Render logs without storing extra monitoring history in the database itself.
