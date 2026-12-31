# Fresh Render deployment and first-run setup

The service boots in a locked setup mode when the database or application
credentials are missing. The repository's `config/sources.yaml` remains the
seed for a new PostgreSQL database; no old history is needed.

1. Deploy the free Go Web Service using `render.yaml`. Render generates the
   private `SETUP_TOKEN` (do not share it).
2. In the service's **Environment** page set **either** `DATABASE_URL` to
   the new PostgreSQL connection URI **or** these variables:

   | Variable | Value |
   |---|---|
   | `PGHOST` | PostgreSQL hostname, without protocol |
   | `PGPORT` | Provider port (default 5432) |
   | `PGDATABASE` | Database name |
   | `PGUSER` | Database login |
   | `PGPASSWORD` | Database password |
   | `PGSSLMODE` | TLS mode (default `require`; use provider guidance) |

   The database user needs the ability to create tables and indexes and to
   read and write data. `DATABASE_URL` takes precedence if both methods are set.
   Do not commit the connection string or password.

3. Save and redeploy. Open `/setup/` and enter the setup token from the
   Render Environment page, a username, and your administrator password.
   You can optionally specify independent Fever credentials and an RSS
   token; if left blank those secrets are cryptographically generated.
4. Save the reader credentials shown once on the success page. Then
   visit `/admin/`, and configure your reader with `/fever/` or
   `/rss/<token>/<source-id>.xml`. Initialization is atomically locked
   in PostgreSQL, so future startups reuse the saved verifiers.

`/healthz` responds with `{"status":"setup_required"}` while waiting for
configuration, but the setup page remains reachable. When initialization
completes the public status is `{"status":"ok"}`; detailed database status
is available after administrator authentication at `/admin/api/status`. No authentication
password or bearer token is persisted in plaintext. Existing environment-based
installations continue to work, but database-backed credentials take precedence.

For bilingual feeds set `GEMINI_API_KEY` (default model
`gemini-3.5-flash-lite`) in Render Environment, or use another supported
translation provider. Without a translation provider, bilingual processing
may not complete. A new database begins with the seven repository sources.

The Go/build and PostgreSQL integration tests continue to run on pushes and
pull requests. The authenticated production smoke job is opt-in via **Run
workflow** in GitHub Actions on main: first set the new reader credentials in
the existing repository Actions Secrets and complete Render initialization.
