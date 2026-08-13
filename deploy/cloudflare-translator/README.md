# FeverBridge free translation worker

This optional Cloudflare Worker implements FeverBridge's translation webhook using Workers AI.

The primary translation model is Meta `@cf/meta/m2m100-1.2b`. If Cloudflare reports temporary capacity exhaustion, the Worker retries the primary model twice with short delays. If the primary model still cannot serve the request (except when the account's free daily allocation is exhausted), the Worker falls back to the multilingual `@cf/zai-org/glm-4.7-flash` model with a translation-only prompt.

It is intended for short RSS/Radar metadata. The Worker strips incoming HTML to text, translates it, escapes the translated text, and returns the FeverBridge webhook shape:

```json
{"text":"<p>translated text</p>"}
```

## Deploy

Requirements: a Cloudflare account and Node.js.

```bash
cd deploy/cloudflare-translator
npm install
npx wrangler login
npx wrangler secret put WEBHOOK_TOKEN
npm run deploy
```

Choose a long random value for `WEBHOOK_TOKEN`. After deployment Wrangler prints a URL similar to:

```text
https://feverbridge-translator.<your-subdomain>.workers.dev
```

Set these environment variables on the Render FeverBridge service:

```text
TRANSLATION_WEBHOOK_URL=https://feverbridge-translator.<your-subdomain>.workers.dev
TRANSLATION_WEBHOOK_TOKEN=<same value as WEBHOOK_TOKEN>
```

Then redeploy/restart FeverBridge. Sources with `bilingual: true` will render a Chinese section followed by the original English section. FeverBridge caches successful translations in process memory for 12 hours to avoid repeatedly consuming the free AI allocation.

## Verify

A GET request shows the configured primary and fallback models:

```bash
curl -sS https://feverbridge-translator.<your-subdomain>.workers.dev/
```

For an authenticated translation test, keep the secret out of shell history:

```bash
read -s TOKEN
curl -sS \
  https://feverbridge-translator.<your-subdomain>.workers.dev/ \
  -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' \
  --data '{"text":"China semiconductor demand is growing.","format":"html","source_lang":"en","target_lang":"zh-CN"}'
```

A successful response contains a `text` field with escaped HTML suitable for FeverBridge.

## Security

The POST endpoint requires `Authorization: Bearer <WEBHOOK_TOKEN>`. Do not commit the token or put it in `wrangler.jsonc`.

The Worker intentionally caps translated input at 4,000 characters. It is suitable for Reuters Radar metadata and short summaries, not for bulk mirroring or translating entire third-party publications.
