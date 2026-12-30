// What the remote gateway (remote.mjs) lets through between a device and the proxy, and how it is written.

import { classificationPath } from '../../engine/src/classification-path.js';
import { notForModels } from '../../engine/src/model-requests.js';

// Cloudflare's own headers must not travel on (they would also reach the upstream API, itself behind Cloudflare), nor any
// forwarding header the caller sent, which the gateway replaces with its own. Trailers are not passed on, so neither is
// the header that announces them.
const DROPPED = new Set(['cdn-loop', 'forwarded', 'x-real-ip', 'host', 'trailer']);

export function cleanHeaders(h, port) {
  const out = {};
  for (const [k, v] of Object.entries(h)) {
    const lk = k.toLowerCase();
    if (lk.startsWith('cf-') || lk.startsWith('x-forwarded-') || DROPPED.has(lk)) continue;
    out[k] = v;
  }
  out['x-forwarded-for'] = String(h['cf-connecting-ip'] || 'tunnel').slice(0, 64);
  out.host = `127.0.0.1:${port}`;
  return out;
}

/**
 * Why a request, or an upgrade, of a device does not go on to the proxy: { status, type, message }, or null. Only
 * requests to a model do, and the list of them is the engine's, which asks the same again. The proxy's control routes
 * stay on this machine.
 */
export function notForDevices(req, isUpgrade) {
  if (req.url.startsWith('/') && /^\/(teamclaude|teamrouter)(\/|$)/i.test(classificationPath(req.url))) {
    return { status: 403, message: 'control routes are only available on the host machine.' };
  }
  return notForModels(req, isUpgrade);
}

/** The first lines of the proxy's answer to an upgrade, as they came. */
export function headOf(r) {
  const lines = [`HTTP/1.1 ${r.statusCode} ${r.statusMessage}`];
  for (let i = 0; i < r.rawHeaders.length; i += 2) lines.push(`${r.rawHeaders[i]}: ${r.rawHeaders[i + 1]}`);
  return lines.join('\r\n') + '\r\n\r\n';
}

export const UNREACHABLE = 'Agent Pool: the proxy on the host machine cannot be reached.';

/** Refuses a request in the words of the model API. One that is already being answered is broken off. */
export function deny(res, code, message, type = code === 401 ? 'authentication_error' : 'api_error') {
  if (res.headersSent) return res.destroy();
  res.writeHead(code, { 'content-type': 'application/json' });
  res.end(JSON.stringify({ type: 'error', error: { type, message } }));
}

/** Refuses an upgrade. */
export function fail(socket, code, text) {
  socket.end(`HTTP/1.1 ${code} ${text}\r\nconnection: close\r\ncontent-length: 0\r\n\r\n`);
}

/** Starts the answer to the device with the head of the proxy's. Returns an error, with a `sentence` for the device, if it cannot. */
export function passHead(answer, res) {
  const { trailer, ...headers } = answer.headers;
  try {
    res.writeHead(answer.statusCode || 502, headers);
  } catch (e) {
    return Object.assign(e, { sentence: 'Agent Pool: the proxy gave an unreadable answer.' });
  }
}
