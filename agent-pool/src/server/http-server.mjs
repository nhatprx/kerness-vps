// The HTTP server of the page: its files for anybody on this computer, the API only with the page's token.

import { createServer } from 'node:http';
import { ROOT, UI_PORT } from './environment.mjs';
import { isAllowed } from './hosted.mjs';
import { send } from './http-io.mjs';
import { TOKEN, tokenOk } from './page-token.mjs';
import { CLOSING, isEnding } from './shutdown.mjs';
import { createUiFiles } from './ui-files.mjs';

/**
 * @param routes the API as [method, path, run]: path is a string, or a pattern whose groups run gets as `match`.
 *   run({ req, res, match }) answers; what it throws is answered with 500.
 */
export function createHttpServer(routes) {
  const serveUiFile = createUiFiles({ root: ROOT, token: TOKEN });

  async function serveApi(req, res, p) {
    if (!isAllowed(req.method, p)) return send(res, 404, { error: 'not found' });      // VPS Control: switched off on a server
    for (const [method, path, run] of routes) {
      if (req.method !== method) continue;
      const match = typeof path === 'string' ? path === p : p.match(path);
      if (match) return run({ req, res, match });
    }
    return send(res, 404, { error: 'not found' });
  }

  return createServer(async (req, res) => {
    // DNS-rebinding guard: only our own host names.
    const host = String(req.headers.host || '');
    if (host !== `127.0.0.1:${UI_PORT}` && host !== `localhost:${UI_PORT}`) return send(res, 403, { error: 'bad host' });
    const base = `http://${host}`;
    if (!URL.canParse(req.url, base)) return send(res, 400, { error: 'This address cannot be read.' });
    const url = new URL(req.url, base);
    const p = url.pathname;
    try {
      if (await serveUiFile(req, res, p)) return;
      if (!p.startsWith('/api/')) return send(res, 404, { error: 'not found' });
      if (!tokenOk(req, url)) return send(res, 401, { error: 'token' });
      if (isEnding() && req.method !== 'GET') return send(res, 503, { error: CLOSING });
      await serveApi(req, res, p);
    } catch (e) {
      send(res, 500, { error: e.message });
    }
  });
}
