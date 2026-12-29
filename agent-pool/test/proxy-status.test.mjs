// Asking the proxy about itself: whatever becomes of the answer, the asking ends.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createServer } from 'node:http';
import { askProxy } from '../src/server/proxy-status.mjs';
import { listen } from './support/cleanup.mjs';

test('an answer that is whole, broken off or not JSON', { timeout: 20_000 }, async t => {
  const ways = {
    '/whole': res => res.end('{"ok":true}'),
    '/cut': res => res.write('{"ok":', () => res.destroy()),
    '/cut-short': res => {
      res.writeHead(200, { 'content-length': 100 });
      res.write('{"ok":true}', () => res.destroy());
    },
    '/words': res => res.end('no'),
  };
  const server = await listen(createServer((req, res) => ways[req.url](res)));
  t.after(server.close);
  const cfg = { proxy: { port: server.port, apiKey: 'made-up' } };
  assert.deepEqual(await askProxy(cfg, '/whole'), { ok: true });
  for (const path of ['/cut', '/cut-short', '/words']) assert.equal(await askProxy(cfg, path), null, path);
});
