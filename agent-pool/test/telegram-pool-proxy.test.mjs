// The pool from Telegram: the proxy started and stopped, and what depends on it running.

import { after, before, test } from 'node:test';
import assert from 'node:assert/strict';
import { createServer } from 'node:http';
import { createServer as createPort } from 'node:net';
import { keyOf, poolWorld } from './support/pool-world.mjs';

const NO_TOKEN = { accessToken: undefined, refreshToken: undefined };
let w;
before(async () => { w = await poolWorld({ special: {
  6: { ...NO_TOKEN, name: 'me@example.com', source: 'agent-pool-mirror' }, 7: { name: 'me@example.com (Acme)' },
  9: { ...NO_TOKEN, name: 'new@example.com' }, 10: { name: 'new@example.com (Acme)' },
} }); });
after(() => w?.close());

test('the proxy is started, asked about, stopped and started again', { timeout: 120_000 }, async () => {
  const other = await new Promise(r => { const s = createPort(c => c.destroy()).listen(w.app.port, '127.0.0.1', () => r(s)); });
  const m = await w.ask('/proxy', /^Proxy/);
  assert.match(m.text, /started outside Agent Pool/);
  assert(!w.button(m, /^(Start|Stop)/));
  await new Promise(r => { other.close(r); });
  await w.tap(m, /^Refresh/);
  const go = w.button(m, /^Start the proxy/).callback_data;
  w.press(go, m.id);
  w.press(go, m.id);
  await w.until('started, twice pressed', () => /^The proxy is on already/.test(m.text), 40_000);
  assert.equal((await w.api('/api/overview')).managed, true);
  await w.tap(m, /^Stop the proxy/);
  assert.match(m.text, /^Stop the proxy\?\nNo session is active right now\.[\s\S]*start it again from here[\s\S]*go to sleep/);
  const old = w.button(m, /^Stop it/).callback_data;
  await w.tap(m, /^Stop it/);
  await w.until('stopped', () => /^The proxy is off now/.test(m.text), 30_000);
  assert.equal((await w.api('/api/overview')).up, false);
  await w.tap(m, /^Start the proxy/);
  await w.until('the bot outlives the proxy', () => /^The proxy is on now/.test(m.text), 40_000);
  await w.pressed(m, old);
  assert.match(m.text, /^Not done: the proxy was started again since you were asked/);
  assert.equal((await w.api('/api/overview')).up, true);
});

test('an account the proxy has not loaded is refused, not swapped for one with a like name', async () => {
  const m = await w.ask('/accounts', /^Accounts/), was = (await w.api('/api/overview')).currents;
  for (const [n, why] of [[6, 'it is not signed in'], [9, 'the running proxy has not loaded this account']]) {
    await w.pressed(m, `pool:v:account:${keyOf(n)}`);
    assert(m.text.includes(`It cannot be put to use now: ${why}. Sign in to it`), m.text);
    assert(!w.button(m, /^Use it/));
    await w.pressed(m, `pool:use:${keyOf(n)}`);
    assert(m.text.startsWith(`Not done: ${why}. Sign in to it`), m.text);
  }
  assert.deepEqual((await w.api('/api/overview')).currents, was);
});

test('an account is put to use while the proxy runs', async () => {
  const m = await w.ask('/accounts', /^Accounts/);
  await w.pressed(m, `pool:v:account:${keyOf(2)}`);
  await w.tap(m, /^Use it now/);
  assert.match(m.text, /^user-2@example\.com is in use now\.[\s\S]*Now: in use/);
  assert((await w.api('/api/overview')).currents.includes('user-2@example.com'));
  await w.pressed(m, `pool:off:${keyOf(8)}`);
  await w.tap(m, /^Use it now/);
  assert.match(m.text, /is chosen, but it cannot be used right now/);
  const home = await w.ask('/pool', /^Agent Pool/);
  assert.match(home.text, /The proxy is on, with 0 active sessions\.[\s\S]*(Claude|Codex) uses /);
});

test('what the running proxy refuses to take over is said to be only saved', async t => {
  await w.api('/api/proxy/stop', {});
  await w.until('off', async () => !(await w.api('/api/overview')).managed);
  const proxy = createServer((req, res) => {
    req.resume();
    if (/reload/.test(req.url)) res.writeHead(500);
    res.end('{"error":"config not valid","accounts":[]}');
  });
  t.after(() => {
    proxy.closeAllConnections();
    proxy.close();
  });
  await new Promise(r => { proxy.listen(w.app.port, '127.0.0.1', r); });
  const m = await w.ask('/accounts', /^Accounts/);
  // Through the engine's own command, its config writer, and the queue of the order.
  const changes = [`off:${keyOf(2)}`, 'threshold:90', `place:${keyOf(2)}:1`,
    'auto:on', 'auto:on', 'auto:off', 'auto:off', `tick:${keyOf(1)}:0`];
  for (const data of changes) {
    await w.pressed(m, `pool:${data}`);
    if (data.startsWith('tick')) assert.match(m.text, /^Not done: what was chosen/);
    else assert.match(m.text, /^It is saved, but the running proxy did not confirm that it took it over\./, data);
  }
  await w.pressed(m, `pool:tick:${keyOf(1)}:0`);
  await w.pressed(m, 'pool:rule:all');
  assert.match(m.text, /^It is saved, but/);
  assert.deepEqual([w.stored(2).disabled, w.config().switchThreshold, w.config().stopWhenOut.mode], [true, 0.9, 'all']);
});

test('nothing secret was sent', () => w.nothingSecret());
