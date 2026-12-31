# Security and private deployments

This repository may be public; running instances and their data are private.
Keep credentials in Render environment settings and GitHub Actions **repository
secrets**, never in commits, issues, URLs shared publicly, screenshots, or logs.

- Keep `REFRESH_TOKEN` separate from the private `RSS_TOKEN`. Configure
  `RSS_REFRESH_TOKEN` in GitHub Actions with the Render refresh token.
  `RENDER_RSS_TOKEN`, if used for optional RSS smoke tests, is the separate RSS
  subscription token. Do not reuse an administrator or Fever password.
- Public `/healthz` returns only the overall status; authenticated
  `/admin/api/status` and the administrator page contain runtime metrics.
- The administrator route limits failed password attempts per connection peer
  (8 failures in a 5-minute window) and concurrent verifications (4).
  The limiter is in memory and resets after a restart. Behind shared proxies,
  multiple clients may share a bucket; do not trust user-supplied forwarded
  headers. This is a local protective measure, not a distributed WAF.
- Private responses use `Cache-Control: no-store`. RSS clients still need the
  token in their subscription URL for compatibility; request URL logging by
  hosting infrastructure or RSS clients is outside application control.
  Never publish full private feed URLs. Redact tokens before sharing logs.
- PostgreSQL is the preferred catalog. If using the legacy GitHub catalog
  fallback, saving private feed URLs to a public repository publishes them.
- Enable GitHub secret scanning and push protection. If an actual secret is
  exposed, revoke/rotate it even if the leaking commit is removed.

Report a vulnerability privately through GitHub's private vulnerability
reporting (if enabled), or contact the repository maintainer without posting
credentials in a public issue.
