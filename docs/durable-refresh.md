# Durable RSS refresh

This upgrade keeps the existing credentials, subscriptions, Fever IDs and database.
The new source_refresh and translation_chunks tables are additive migrations.
The latest ready version remains visible while changed or new articles are queued.
Recent content is retained for up to seven days since last observed in the feed,
limited to 120 articles / roughly 10 MiB of checkpoints per source. There is no
historical import. Previously stored Fever read/saved metadata is not reset.
Each cached translation chunk is retained for seven days; expired caches are
cleaned on startup and hourly while running.

Source jobs run at most two at once; upstream HTTP is limited globally to four
requests at a time. Gemini has one concurrent request and defaults to 6 RPM
(configurable with GEMINI_RPM; actual project limits still apply). Successful
chunks use a content/language/model hash and are reused after restart. Partial
provider output is retried for missing chunks; an article is published only
when its required body and title translations return. Full-text extraction
may still be unavailable from publishers; incomplete extraction is not labeled
complete. Reuters Radar intentionally translates available headline metadata only.

Model: GEMINI_MODEL=gemini-3.5-flash-lite; set GEMINI_API_KEY in Render.
Never commit API keys or send them in chat.

## Scheduled refresh on Render Free

The app processes due feeds at startup and checks every minute while awake.
A free instance can sleep when idle; in-process timing is best effort only.
Use the optional actual-work GitHub Actions schedule for roughly 30-minute
external triggers. It is disabled until explicitly opted in, may be delayed
by Actions capacity, and uses the repository's included Actions minutes.

1. In Render Environment, locate the newly generated REFRESH_TOKEN.
2. In repository Settings > Secrets and variables > Actions, create a secret
   named RSS_REFRESH_TOKEN with the same value. Do not put the value in code.
3. Create a repository variable RSS_REFRESH_ENABLED with value true.
4. Run "Refresh RSS" manually once under Actions. HTTP 202 means due work was
   queued, not that all article processing is complete. Inspect the admin page
   and its authenticated /admin/api/status endpoint for complete/pending articles.
   Public /healthz reports only overall status.

Disable the schedule by removing RSS_REFRESH_ENABLED. No paid Render resource
is created. For hard timing guarantees use separately authorized always-on or
scheduled compute.
