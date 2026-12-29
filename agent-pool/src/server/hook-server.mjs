// Where the hooks of Claude Code arrive: its questions (approvals.mjs), and which chats are open (open-chats.mjs).

import { timingSafeEqual } from 'node:crypto';
import { createServer } from 'node:http';
import { HOOK_PATH } from './claude-hooks.mjs';
import { OPEN_PATH } from './open-chats.mjs';

const MAX_BODY = 8 * 1024 * 1024;

/** Receives the hooks on their own port, so the address in Claude Code's settings stays the same between launches. */
export async function hookServer({ port, secret, onAsk, onOpen }) {
  const want = Buffer.from(`Bearer ${secret}`);
  async function answer(req, res, body) {
    if (req.url === OPEN_PATH) {
      try { await onOpen(String(JSON.parse(body).session_id || ''), req.headers['x-pid']); } catch { /* not ours */ }
      return res.writeHead(204).end();
    }
    const gone = new AbortController();
    res.on('close', () => { if (!res.writableFinished) gone.abort(); });
    let out = null;
    try { out = await onAsk(JSON.parse(body), gone.signal); } catch { /* asked on the computer */ }
    if (gone.signal.aborted) return;
    res.writeHead(200, { 'content-type': 'application/json' });
    res.end(out ? JSON.stringify(out) : '');
  }
  const server = createServer((req, res) => {
    const got = Buffer.from(String(req.headers.authorization || ''));
    if (got.length !== want.length || !timingSafeEqual(got, want)) return res.writeHead(401).end();
    if (req.method !== 'POST' || ![HOOK_PATH, OPEN_PATH].includes(req.url)) return res.writeHead(404).end();
    const parts = [];
    let size = 0;
    req.on('data', d => {
      size += d.length;
      if (size > MAX_BODY) req.destroy();
      else parts.push(d);
    });
    req.on('error', () => {});
    req.on('end', () => answer(req, res, Buffer.concat(parts).toString('utf8')));
  }).on('error', () => {});      // a connection that could not be taken
  const listen = p => new Promise((ok, fail) => {
    server.once('error', fail);
    server.listen(p, '127.0.0.1', () => {
      server.off('error', fail);
      ok();
    });
  });
  await listen(port || 0).catch(e => {
    // EACCES: after a restart Windows reserves ranges of ports (Hyper-V, Docker), and the saved one may fall in one.
    if (!port || !['EADDRINUSE', 'EACCES'].includes(e.code)) throw e;
    return listen(0);
  });
  return {
    port: server.address().port,
    close() {
      server.close();
      server.closeAllConnections();
    },
  };
}
