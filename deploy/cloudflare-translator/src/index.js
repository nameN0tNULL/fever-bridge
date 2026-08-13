const MODEL = '@cf/meta/m2m100-1.2b';
const FALLBACK_MODEL = '@cf/zai-org/glm-4.7-flash';
const RETRY_DELAYS_MS = [150, 450];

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
  return value === ['Bearer', env.WEBHOOK_TOKEN].join(' ');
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

function message(error) {
  return String(error?.message || error || 'unknown Workers AI error');
}

function isCapacityError(error) {
  const text = message(error).toLowerCase();
  return text.includes('3040') || text.includes('capacity temporarily exceeded') || text.includes('out of capacity');
}

function isQuotaError(error) {
  const text = message(error).toLowerCase();
  return text.includes('3036') || text.includes('daily free allocation');
}

function sleep(ms) {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

async function primaryTranslate(env, text, sourceLang, targetLang) {
  let lastError;
  for (let attempt = 0; attempt <= RETRY_DELAYS_MS.length; attempt++) {
    try {
      const result = await env.AI.run(MODEL, {
        text,
        source_lang: sourceLang,
        target_lang: targetLang,
      });
      const translated = String(result?.translated_text || '').trim();
      if (!translated) throw new Error('translation model returned no text');
      return translated;
    } catch (error) {
      lastError = error;
      if (!isCapacityError(error) || attempt === RETRY_DELAYS_MS.length) break;
      await sleep(RETRY_DELAYS_MS[attempt]);
    }
  }
  throw lastError;
}

function generatedText(result) {
  const value = result?.choices?.[0]?.message?.content ?? result?.choices?.[0]?.text ?? result?.response;
  if (Array.isArray(value)) {
    return value.map((part) => typeof part === 'string' ? part : (part?.text || '')).join('').trim();
  }
  return String(value || '').trim();
}

async function fallbackTranslate(env, text, sourceLang, targetLang) {
  const result = await env.AI.run(FALLBACK_MODEL, {
    messages: [
      {
        role: 'system',
        content: 'Translate faithfully. Output only the translation, without explanations, labels, quotes, or Markdown. Preserve URLs, names, numbers, and line breaks.',
      },
      {
        role: 'user',
        content: `Translate from ${sourceLang} to ${targetLang}:\n\n${text}`,
      },
    ],
    temperature: 0,
    max_completion_tokens: 1200,
  });
  const translated = generatedText(result);
  if (!translated) throw new Error('fallback translation model returned no text');
  return translated;
}

async function translate(env, text, sourceLang, targetLang) {
  try {
    return await primaryTranslate(env, text, sourceLang, targetLang);
  } catch (primaryError) {
    if (isQuotaError(primaryError)) throw primaryError;
    try {
      return await fallbackTranslate(env, text, sourceLang, targetLang);
    } catch (fallbackError) {
      throw new Error(`primary: ${message(primaryError)}; fallback: ${message(fallbackError)}`);
    }
  }
}

export default {
  async fetch(request, env) {
    if (request.method === 'GET') {
      return json({ ok: true, model: MODEL, fallback_model: FALLBACK_MODEL, primary_retries: RETRY_DELAYS_MS.length });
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

    const limited = text.slice(0, 4000);

    try {
      const translated = await translate(env, limited, sourceLang, targetLang);
      return json({ text: `<p>${escapeHTML(translated).replace(/\n/g, '<br>')}</p>` });
    } catch (error) {
      return json({ error: message(error) }, 502);
    }
  },
};
