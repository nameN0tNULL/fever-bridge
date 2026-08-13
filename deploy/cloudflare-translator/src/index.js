const MODEL = '@cf/meta/m2m100-1.2b';

function json(data, status = 200) {
  return new Response(JSON.stringify(data), {
    status,
    headers: {
      'content-type': 'application/json; charset=utf-8',
      'cache-control': 'no-store',
      'x-content-type-options': 'nosniff',
    },
  });
}

function authorized(request, env) {
  if (!env.WEBHOOK_TOKEN) return false;
  const value = request.headers.get('authorization') || '';
  return value === `Bearer ${env.WEBHOOK_TOKEN}`;
}

function htmlToText(input) {
  return String(input || '')
    .replace(/<script\b[^>]*>[\s\S]*?<\/script>/gi, ' ')
    .replace(/<style\b[^>]*>[\s\S]*?<\/style>/gi, ' ')
    .replace(/<br\s*\/?>/gi, '\n')
    .replace(/<\/p\s*>/gi, '\n')
    .replace(/<\/div\s*>/gi, '\n')
    .replace(/<\/h[1-6]\s*>/gi, '\n')
    .replace(/<[^>]+>/g, ' ')
    .replace(/&nbsp;/gi, ' ')
    .replace(/&amp;/gi, '&')
    .replace(/&lt;/gi, '<')
    .replace(/&gt;/gi, '>')
    .replace(/&quot;/gi, '"')
    .replace(/&#39;/gi, "'")
    .replace(/[ \t]+/g, ' ')
    .replace(/\n\s+/g, '\n')
    .replace(/\n{3,}/g, '\n\n')
    .trim();
}

function escapeHTML(input) {
  return String(input)
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;');
}

function normalizeLang(value, fallback) {
  const v = String(value || fallback || '').toLowerCase();
  if (v.startsWith('zh')) return 'zh';
  if (v.startsWith('en')) return 'en';
  return v || fallback;
}

export default {
  async fetch(request, env) {
    if (request.method === 'GET') {
      return json({ ok: true, model: MODEL });
    }
    if (request.method !== 'POST') {
      return json({ error: 'method not allowed' }, 405);
    }
    if (!authorized(request, env)) {
      return json({ error: 'unauthorized' }, 401);
    }

    let body;
    try {
      body = await request.json();
    } catch {
      return json({ error: 'invalid JSON' }, 400);
    }

    const sourceLang = normalizeLang(body.source_lang, 'en');
    const targetLang = normalizeLang(body.target_lang, 'zh');
    const text = body.format === 'html' ? htmlToText(body.text) : String(body.text || '').trim();
    if (!text) return json({ error: 'text is required' }, 400);

    // Reuters Radar sends only short discovery metadata. Keep a conservative
    // limit so one malformed request cannot burn through the free AI quota.
    const limited = text.slice(0, 4000);

    try {
      const result = await env.AI.run(MODEL, {
        text: limited,
        source_lang: sourceLang,
        target_lang: targetLang,
      });
      const translated = result?.translated_text;
      if (!translated) return json({ error: 'translation model returned no text' }, 502);
      return json({ text: `<p>${escapeHTML(translated).replace(/\n/g, '<br>')}</p>` });
    } catch (error) {
      return json({ error: String(error?.message || error) }, 502);
    }
  },
};
