// Whatever the target of a request looks like, the proxy sends the credential of an account to the configured host only.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { ACCOUNT_KEY, CODEX_UPSTREAM, engineWorld, UPSTREAM } from './support/engine-world.mjs';
import { ask, DEVICE_KEY, POOL_KEY, raw, upgradeText } from './support/remote-world.mjs';
import { tunnel } from './support/tunnel.mjs';

const NOT_PATHS = ['other://x/v1/messages', 'other://x/backend-api/codex/responses', 'other://x/api/oauth/profile', '*'];
// Refused before the proxy sees them on HTTP/1, but not on HTTP/2.
const NO_SLASH = ['http:/v1/messages', '@other.example.com/v1/messages', ':81/v1/messages', '.example.com/v1/messages', 'v1/messages',
  '\\v1/messages'];
// Odd, and still paths: with the key of the pool they may be served, but only by the configured host.
const ODD_PATHS = ['//other.example.com/v1/messages', '/\\other.example.com/v1/messages', '/@other.example.com/v1/messages',
  '/:81/v1/messages', '/%2f%2fother.example.com', '/%40other.example.com', '/tc-acct/A//other.example.com/v1/x',
  '/tc-acct/A/@other.example.com'];
const BODY = { headers: { 'content-type': 'application/json' }, body: '{"model":"m","max_tokens":1,"messages":[]}' };
const PATHS = [['/v1/messages?beta=true&x=//y', UPSTREAM], ['/tc-acct/C/backend-api/codex/responses?a=1', CODEX_UPSTREAM]];

const onlyConfigured = w => {
  for (const host of [...w.hosts(), ...w.got.map(r => r.host)]) assert([UPSTREAM, CODEX_UPSTREAM].includes(host), host);
};

for (const place of ['port', 'gateway']) {
  test(`a target that is not a path gets 400 and nothing is sent (${place})`, async t => {
    const w = await engineWorld(t);
    for (const path of NOT_PATHS) {
      for (const options of [{ method: 'GET' }, { method: 'POST', ...BODY }]) {
        const answer = await ask(w[place], { ...options, path });
        assert.equal(answer.status, 400, `${options.method} ${path}: ${answer.text}`);
        assert.match(answer.text, /must be a path/);
      }
      assert.match((await raw(w[place], upgradeText(path))).text, /^HTTP\/1\.1 400 /, path);
    }
    for (const path of NO_SLASH) assert.match((await raw(w[place], upgradeText(path))).text, /^(HTTP\/1\.1 400 |$)/, path);
    assert.deepEqual([w.got, w.hosts()], [[], []]);
  });

}

test('with the key of the pool, paths, plain and odd, reach the configured host as written', async t => {
  const w = await engineWorld(t), key = POOL_KEY, headers = [`x-api-key: ${POOL_KEY}`];
  for (const [path, host] of PATHS) {
    assert.equal((await ask(w.port, { ...BODY, key, path })).text, '{"from":"upstream"}', path);
    const { headers: sent, ...last } = w.got.at(-1);
    assert.deepEqual(last, { host, url: path.replace('/tc-acct/C', '') });
    assert(JSON.stringify(sent).includes(ACCOUNT_KEY), 'with the credential of the account');
  }
  assert.match((await raw(w.port, upgradeText('/v1/ws?a=1', headers))).text, /^HTTP\/1\.1 101 /);
  assert.deepEqual([w.got.at(-1).host, w.got.at(-1).url], [UPSTREAM, '/v1/ws?a=1']);
  for (const path of ODD_PATHS) {
    await ask(w.port, { ...BODY, key, path });
    await raw(w.port, upgradeText(path, headers));
  }
  assert(w.got.length > ODD_PATHS.length, 'they were tried');
  onlyConfigured(w);
});

test('inside a tunnel the same targets, and whole addresses, get 400', async t => {
  const w = await engineWorld(t);
  const send = await tunnel(t, w.port);
  for (const path of [...NOT_PATHS, ...NO_SLASH, 'http://other.example.com/v1/messages']) assert.equal(await send(path), 400, path);
  assert.deepEqual([w.got, w.hosts()], [[], []]);
  assert.equal(await send('/v1/messages'), 200);
  for (const path of ODD_PATHS) await send(path);
  onlyConfigured(w);
});

test('a whole http address is still fetched from its own host, without the account', async t => {
  const w = await engineWorld(t);
  const path = 'http://printer.example.com/page?a=1';
  assert.equal((await ask(w.port, { path, method: 'GET', key: POOL_KEY })).status, 200);
  assert.deepEqual([w.got[0].host, w.got[0].url, w.hosts()], ['printer.example.com', '/page?a=1', ['printer.example.com']]);
  const sent = JSON.stringify(w.got[0].headers);
  assert(!sent.includes(ACCOUNT_KEY) && !sent.includes(POOL_KEY), sent);
  for (const place of ['port', 'gateway']) assert.equal((await ask(w[place], { path, method: 'GET', key: DEVICE_KEY })).status, 400, place);
  assert.equal(w.got.length, 1);
});
