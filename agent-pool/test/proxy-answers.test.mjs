// Answers of another server that cannot be passed on: the client gets 502, and the proxy goes on for everybody else.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createServer } from 'node:http';
import { serveLocalAIPassthrough } from '../engine/src/local-ai.js';
import { listen } from './support/cleanup.mjs';
import { engineWorld } from './support/engine-world.mjs';
import { ask, POOL_KEY, raw, upgradeText } from './support/remote-world.mjs';
import { tunnel } from './support/tunnel.mjs';

const HEADS = ['099 Odd', '000 Odd', '200 OK\r\nx-odd: a\x01b'];
const RELAYED = [['GET', 'http://printer.example.com/page'], ['GET', '/v1/code/sessions'], ['POST', '/v1/oauth/token']];
const plain = head => (req, res) => res.socket.end(`HTTP/1.1 ${head}\r\nconnection: close\r\n\r\nok`);

/** Answers with `head` from now on; `goesOn` checks that the proxy serves the next request. */
function answers(w) {
  const good = w.upstream.answer;
  return {
    say(head) {
      w.upstream.answer = plain(head);
      w.upstream.upgrade = (req, socket) => plain(head)(req, { socket });
    },
    async goesOn(what) {
      w.upstream.answer = good;
      assert.equal((await ask(w.port, { key: POOL_KEY, method: 'GET', path: '/v1/code/sessions' })).status, 200, what);
    },
  };
}

test('a relayed request gets 502', async t => {
  const w = await engineWorld(t);
  const { say, goesOn } = answers(w);
  for (const [method, path] of RELAYED) {
    for (const head of HEADS) {
      say(head);
      const answer = await ask(w.port, { key: POOL_KEY, method, path });
      assert.deepEqual([answer.status, JSON.parse(answer.text).error.type], [502, 'proxy_error'], `${path} ${head}`);
      await goesOn(`after ${path} ${head}`);
    }
  }
});

test('a request on an account is refused, and an upgrade gets 502', async t => {
  const w = await engineWorld(t);
  const { say, goesOn } = answers(w);
  say(HEADS[0]);
  assert((await ask(w.port, { body: '{"model":"m","max_tokens":1,"messages":[]}' })).status >= 400);
  assert.match((await raw(w.port, upgradeText('/v1/ws', [`x-api-key: ${POOL_KEY}`]))).text, /^HTTP\/1\.1 502 Bad Gateway\r\n/);
  await goesOn('after an account');
});

// HTTP/2 knows fewer statuses than HTTP/1.
test('inside a tunnel an answer that HTTP/2 cannot carry gives 502', async t => {
  const w = await engineWorld(t);
  const { say, goesOn } = answers(w);
  const send = await tunnel(t, w.port);
  for (const head of ['099 Odd', '600 Odd', '999 Odd']) {
    say(head);
    assert.equal(await send('/v1/code/sessions'), 502, head);
    await goesOn(`after ${head}`);
  }
});

test('local AI that answers so gives 502', async t => {
  const instance = await listen(createServer(plain(HEADS[0])));
  t.after(instance.close);
  const localAI = { enabled: () => true, ensureRunning: async () => ({ url: instance.url, key: 'made-up' }) };
  const front = await listen(createServer((req, res) => serveLocalAIPassthrough(req, res, localAI)));
  t.after(front.close);
  const answer = await ask(front.port, { path: '/v1/embeddings', body: '{}' });
  assert.equal(answer.status, 502);
  assert.match(answer.text, /local AI did not answer/);
});
