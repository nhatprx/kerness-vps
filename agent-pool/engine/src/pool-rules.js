// Agent Pool addition (not in upstream teamclaude): the user's global rules, added to every
// request an agent sends through this proxy, whichever agent or machine it comes from.
//
// The app writes the rules to the JSON file named by AGENT_POOL_RULES ({ text }). The file is
// checked on every request, so a change applies at once, without a restart.

import { readFileSync, statSync } from 'node:fs';
import { gunzipSync, brotliDecompressSync, zstdDecompressSync } from 'node:zlib';
import { classificationPath } from './classification-path.js';

const HEADER = '# Global rules\nThe user set these rules for every agent session. Always follow them.\n\n';
const MAX_DECODED = 256 * 1024 * 1024;

let cache = { file: '', stamp: '', text: '', exists: false };

/** The current rules; `exists` is true once the user has ever saved any, even if now empty. */
export function currentRules(file = process.env.AGENT_POOL_RULES) {
  if (!file) return { text: '', exists: false };
  let stamp;
  try { const s = statSync(file); stamp = `${s.mtimeMs}:${s.size}:${s.ino}`; } catch { return { text: '', exists: false }; }
  if (cache.file !== file || cache.stamp !== stamp) {
    try {
      const text = JSON.parse(readFileSync(file, 'utf8'))?.text;
      cache = { file, stamp, text: typeof text === 'string' ? text.trim() : '', exists: true };
    } catch (e) {
      // Keep what was in force: a half-readable file must not silently drop the rules.
      console.error(`[TeamClaude] Could not read the global rules: ${e?.message || e}`);
      cache = { ...cache, file, stamp, exists: true };
    }
  }
  return { text: cache.text, exists: cache.exists };
}

/** What kind of model request `url` is, or null when it carries no prompt. */
export function promptKind(url) {
  const path = classificationPath(url).replace(/\/+$/, '');
  if (path.endsWith('/v1/messages') || path.endsWith('/v1/messages/count_tokens')) return 'messages';
  if (path.endsWith('/responses')) return 'responses';
  if (path.endsWith('/chat/completions')) return 'chat';
  return null;
}

function decode(body, encoding) {
  const opts = { maxOutputLength: MAX_DECODED };
  switch (String(encoding || '').trim().toLowerCase()) {
    case '': case 'identity': return body;
    case 'gzip': return gunzipSync(body, opts);
    case 'br': return brotliDecompressSync(body, opts);
    case 'zstd': return zstdDecompressSync ? zstdDecompressSync(body, opts) : null;
    default: return null;
  }
}

/**
 * `body` with the rules added. Returns the same buffer when there is nothing to add. A compressed
 * body is sent on decompressed, and its content-encoding header is removed from `headers`.
 * @param {Buffer} body
 * @param {string|undefined} url
 * @param {import('node:http').OutgoingHttpHeaders} headers
 * @param {string} [rules]
 * @returns {Buffer}
 */
export function applyRules(body, url, headers, rules = currentRules().text) {
  if (!rules || !Buffer.isBuffer(body) || !body.length) return body;
  const kind = promptKind(url);
  if (!kind) return body;
  const encKey = Object.keys(headers).find(k => k.toLowerCase() === 'content-encoding');
  let obj;
  try {
    const plain = decode(body, encKey && headers[encKey]);
    if (!plain) throw new Error(`unsupported content-encoding ${JSON.stringify(headers[encKey])}`);
    obj = JSON.parse(plain.toString('utf8'));
  } catch (e) {
    console.error(`[TeamClaude] Global rules not added to a request: ${String(e?.message || e).slice(0, 200)}`);
    return body;
  }
  if (!obj || typeof obj !== 'object' || Array.isArray(obj)) return body;
  const text = HEADER + rules;

  if (kind === 'messages') {
    // After the client's own blocks: Anthropic checks the first one on subscription accounts.
    if (Array.isArray(obj.system)) obj.system = [...obj.system, { type: 'text', text }];
    else if (typeof obj.system === 'string' && obj.system) obj.system = `${obj.system}\n\n${text}`;
    // A thread continue without a system prompt goes on with the one its thread was created with.
    else if (obj.thread?.type === 'continue') return body;
    else obj.system = text;
  } else if (kind === 'responses') {
    // Continues a stored response, which already starts with the rules.
    if (obj.previous_response_id) return body;
    const item = { type: 'message', role: 'developer', content: [{ type: 'input_text', text }] };
    if (Array.isArray(obj.input)) obj.input = [item, ...obj.input];
    else if (typeof obj.input === 'string') obj.input = [item, { type: 'message', role: 'user', content: [{ type: 'input_text', text: obj.input }] }];
    else return body;
  } else {
    if (!Array.isArray(obj.messages)) return body;
    obj.messages = [{ role: 'system', content: text }, ...obj.messages];
  }
  if (encKey) delete headers[encKey];
  return Buffer.from(JSON.stringify(obj), 'utf8');
}

/**
 * Whether the history may hold thinking blocks produced under other rules (or none): the API
 * refuses those unless asked to drop them (see bindingBody in model-fallback.js).
 */
export function mayHoldOldThinking(body, url) {
  return currentRules().exists && promptKind(url) === 'messages' && Buffer.isBuffer(body)
    && (body.includes('"type":"thinking"') || body.includes('"type":"redacted_thinking"'));
}
