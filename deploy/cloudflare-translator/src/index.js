const MODEL = '@cf/meta/m2m100-1.2b';
const FALLBACK_MODEL = '@cf/zai-org/glm-4.7-flash';
const RETRY_DELAYS_MS = [150, 450];
const CHUNK_CHARS = 900;
const CHUNK_CONCURRENCY = 4;
const MAX_TEXT_CHARS = 48000;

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

function decodeNumericEntities(input) {
  return String(input || '')
    .replace(/&#x([0-9a-f]+);/gi, (_, hex) => {
      const code = Number.parseInt(hex, 16);
      return Number.isFinite(code) ? String.fromCodePoint(code) : _;
    })
    .replace(/&#([0-9]+);/g, (_, dec) => {
      const code = Number.parseInt(dec, 10);
      return Number.isFinite(code) ? String.fromCodePoint(code) : _;
    });
}

function htmlToText(input) {
  return decodeNumericEntities(String(input || ''))
    .replace(/<script\b[^>]*>[\s\S]*?<\/script>/gi, ' ')
    .replace(/<style\b[^>]*>[\s\S]*?<\/style>/gi, ' ')
    .replace(/<br\s*\/?>/gi, '\n')
    .replace(/<\/(?:p|div|blockquote|li|pre|h[1-6])\s*>/gi, '\n\n')
    .replace(/<li\b[^>]*>/gi, '• ')
    .replace(/<[^>]+>/g, ' ')
    .replace(/&nbsp;/gi, ' ')
    .replace(/&amp;/gi, '&')
    .replace(/&lt;/gi, '<')
    .replace(/&gt;/gi, '>')
    .replace(/&quot;/gi, '"')
    .replace(/&#39;/gi, "'")
    .replace(/[ \t]+/g, ' ')
    .replace(/ *\n */g, '\n')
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

function splitLongPart(part, limit) {
  const out = [];
  let rest = part.trim();
  while (rest.length > limit) {
    let cut = rest.lastIndexOf('. ', limit);
    if (cut < Math.floor(limit * 0.55)) cut = rest.lastIndexOf(' ', limit);
    if (cut < Math.floor(limit * 0.4)) cut = limit;
    else cut += 1;
    out.push(rest.slice(0, cut).trim());
    rest = rest.slice(cut).trim();
  }
  if (rest) out.push(rest);
  return out;
}

function chunkText(text, limit = CHUNK_CHARS) {
  const chunks = [];
  let current = '';
  const paragraphs = String(text || '').split(/\n{2,}/).map((x) => x.trim()).filter(Boolean);
  for (const paragraph of paragraphs) {
    for (const part of splitLongPart(paragraph, limit)) {
      const candidate = current ? `${current}\n\n${part}` : part;
      if (candidate.length <= limit) {
        current = candidate;
      } else {
        if (current) chunks.push(current);
        current = part;
      }
    }
  }
  if (current) chunks.push(current);
  return chunks;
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
    max_completion_tokens: 1800,
  });
  const translated = generatedText(result);
  if (!translated) throw new Error('fallback translation model returned no text');
  return translated;
}

async function translateOne(env, text, sourceLang, targetLang) {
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

async function translateChunks(env, chunks, sourceLang, targetLang) {
  const out = new Array(chunks.length);
  let next = 0;
  const workers = Math.min(CHUNK_CONCURRENCY, chunks.length);
  await Promise.all(Array.from({ length: workers }, async () => {
    while (true) {
      const index = next++;
      if (index >= chunks.length) return;
      out[index] = await translateOne(env, chunks[index], sourceLang, targetLang);
    }
  }));
  return out;
}

function paragraphsHTML(parts, truncated) {
  const body = parts
    .map((part) => `<p>${escapeHTML(part).replace(/\n/g, '<br>')}</p>`)
    .join('');
  if (!truncated) return body;
  return body + '<p><small>译文已达到免费翻译单篇长度上限；英文原文仍完整保留。</small></p>';
}

export default {
  async fetch(request, env) {
    if (request.method === 'GET') {
      return json({
        ok: true,
        model: MODEL,
        fallback_model: FALLBACK_MODEL,
        primary_retries: RETRY_DELAYS_MS.length,
        chunk_chars: CHUNK_CHARS,
        chunk_concurrency: CHUNK_CONCURRENCY,
        max_text_chars: MAX_TEXT_CHARS,
      });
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
    const text = body.format === 'html' ? htmlToText(body.text) : decodeNumericEntities(String(body.text || '')).trim();
    if (!text) return json({ error: 'text is required' }, 400);

    const truncated = text.length > MAX_TEXT_CHARS;
    const limited = text.slice(0, MAX_TEXT_CHARS);
    const chunks = chunkText(limited);
    if (!chunks.length) return json({ error: 'text is required' }, 400);

    try {
      const translated = await translateChunks(env, chunks, sourceLang, targetLang);
      return json({
        text: paragraphsHTML(translated, truncated),
        chunks: chunks.length,
        truncated,
      });
    } catch (error) {
      return json({ error: message(error) }, 502);
    }
  },
};
