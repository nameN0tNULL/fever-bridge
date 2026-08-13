# FeverBridge free translation worker

This optional Cloudflare Worker implements FeverBridge's translation webhook using Workers AI and Meta `m2m100-1.2b`.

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

Then redeploy/restart FeverBridge. Sources with `bilingual: true` will render a Chinese section followed by the original English section. FeverBridge caches successful translations in process memory for 12 hours to avoid repeatedly consuming the free AI quota.

## Security

The POST endpoint requires `Authorization: Bearer <WEBHOOK_TOKEN>`. Do not commit the token or put it in `wrangler.jsonc`.

The Worker intentionally caps translated input at 4,000 characters. It is suitable for Reuters Radar metadata and short summaries, not for bulk mirroring or translating entire third-party publications.
