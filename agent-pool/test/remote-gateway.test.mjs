// The gateway of remote access: which requests of another device reach the proxy, and what they carry there.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { ask, DEVICE_KEY, openGateway, raw, remoteWorld, upgradeText } from './support/remote-world.mjs';

async function gateway(t, options) {
  const world = await remoteWorld(t, options);
  return { world, port: await openGateway(world), seen: world.proxy.requests };
}

test('without a key nothing reaches the proxy', async t => {
  const { port, seen } = await gateway(t);
  for (const request of [{ key: null }, { key: '' }, { key: null, path: '/teamclaude/status' }, { key: null, method: 'GET', path: '/' }]) {
    const answer = await ask(port, request);
    assert.equal(answer.status, 401);
    assert.equal(answer.headers['content-type'], 'application/json');
    assert.deepEqual(JSON.parse(answer.text), {
      type: 'error', error: { type: 'authentication_error', message: 'Agent Pool: this device has no key (x-api-key).' },
    });
  }
  const bearer = await ask(port, { key: null, headers: { authorization: `Bearer ${DEVICE_KEY}` } });
  assert.equal(bearer.status, 401, 'only x-api-key counts');
  assert.equal(seen.length, 0);
});

// The gateway only asks that there is a key. Whether it is a good one is the proxy's business.
test('any key is passed on, right or wrong or removed, and the answer comes back', async t => {
  const { world, port, seen } = await gateway(t);
  world.proxy.answer = (req, res) => res.writeHead(req.headers['x-api-key'] === DEVICE_KEY ? 200 : 401, { 'x-from': 'proxy' }).end('said');
  for (const [key, status] of [[DEVICE_KEY, 200], ['apd-wrong', 401], ['apd-removed-long-ago', 401]]) {
    const answer = await ask(port, { key });
    assert.deepEqual([answer.status, answer.headers['x-from'], answer.text], [status, 'proxy', 'said']);
    assert.equal(seen.at(-1).headers['x-api-key'], key);
  }
});

const REFUSED = ['/teamclaude', '/teamclaude/', '/teamclaude/status', '/teamclaude/reload?now=1', '/teamclaude?x=1',
  '/TeamClaude/Status', '/teamrouter', '/TEAMROUTER/switch'];
// Look like control routes, or could be read as one, and pass the gateway all the same.
const PASSED = ['/', '/v1/messages?beta=true', '/v1/models', '/teamclaudex', '/v1/teamclaude', '//teamclaude/status',
  '/%74eamclaude/status', '/teamclaude%2Fstatus', '/./teamclaude/status', '/v1/../teamclaude/status',
  '/teamclaude\\status'];
const WHOLE = ['http://127.0.0.1:1/teamclaude/status', 'http://printer.example/admin'];

test('control routes are refused in any letter case', async t => {
  const { port, seen } = await gateway(t);
  for (const path of REFUSED) {
    for (const method of ['GET', 'POST', 'DELETE']) {
      const answer = await ask(port, { path, method });
      assert.equal(answer.status, 403, `${method} ${path}`);
      assert.equal(JSON.parse(answer.text).error.type, 'api_error');
      assert.match(answer.text, /control routes are only available on the host machine/);
    }
  }
  assert.equal(seen.length, 0);
});

test('every other path and method passes as written, also odd spellings', async t => {
  const { port, seen } = await gateway(t);
  for (const path of PASSED) {
    assert.equal((await ask(port, { path, method: 'GET' })).status, 200, path);
    assert.equal(seen.at(-1).url, path);
  }
  for (const method of ['HEAD', 'PUT', 'PATCH', 'DELETE', 'OPTIONS']) {
    assert.equal((await ask(port, { method })).status, 200, method);
    assert.equal(seen.at(-1).method, method);
  }
});

test('an absolute address is refused, as devices only use paths', async t => {
  const { port, seen } = await gateway(t);
  for (const path of WHOLE) {
    const answer = await ask(port, { path, method: 'GET' });
    assert.equal(answer.status, 400, path);
    assert.equal(JSON.parse(answer.text).error.message, 'Agent Pool: the address must be a path that starts with "/".');
    assert.match((await raw(port, upgradeText(path))).text, /^HTTP\/1\.1 400 /, path);
  }
  assert.equal(seen.length, 0);
});

test('CONNECT is not served', async t => {
  const { port, seen } = await gateway(t);
  const got = await raw(port, `CONNECT example.com:443 HTTP/1.1\r\nhost: example.com:443\r\nx-api-key: ${DEVICE_KEY}\r\n\r\n`);
  assert.deepEqual(got, { text: '', closed: true });
  assert.equal(seen.length, 0);
});

const SENT = {
  'cf-connecting-ip': '203.0.113.7', 'cf-ray': 'r', 'CF-IPCountry': 'NL', 'cdn-loop': 'cloudflare', 'x-forwarded-for': '127.0.0.1',
  'x-forwarded-proto': 'https', 'x-forwarded-host': 'h', forwarded: 'for=127.0.0.1', 'x-real-ip': '127.0.0.1',
  'true-client-ip': '203.0.113.7', 'proxy-authorization': 'Basic made-up', cookie: 'a=1', origin: 'https://example.com',
  authorization: 'Bearer made-up', 'anthropic-version': '1',
};
const KEPT = ['true-client-ip', 'proxy-authorization', 'cookie', 'origin', 'authorization', 'anthropic-version'];

test('forwarding headers are replaced by one of its own, and the host is the proxy', async t => {
  const { world, port, seen } = await gateway(t);
  await ask(port, { headers: SENT, body: 'hello' });
  const { headers, body } = seen[0];
  assert.equal(body, 'hello');
  assert.equal(headers['x-forwarded-for'], '203.0.113.7');
  assert.equal(headers.host, `127.0.0.1:${world.proxy.port}`);
  const gone = Object.keys(headers).filter(name => /^(cf-|cdn-loop|forwarded|x-real-ip|x-forwarded-(?!for))/.test(name));
  assert.deepEqual(gone, []);
  for (const name of KEPT) assert.equal(headers[name], SENT[name], name);
});

test('the proxy always sees a forwarded request, whatever Cloudflare said of the caller', async t => {
  const { port, seen } = await gateway(t);
  await ask(port);
  assert.equal(seen.at(-1).headers['x-forwarded-for'], 'tunnel');
  await ask(port, { headers: { 'cf-connecting-ip': '' } });
  assert.equal(seen.at(-1).headers['x-forwarded-for'], 'tunnel');
  await ask(port, { headers: { 'cf-connecting-ip': 'x'.repeat(200) } });
  assert.equal(seen.at(-1).headers['x-forwarded-for'], 'x'.repeat(64));
});

test('what the proxy answers goes back untouched, headers included', async t => {
  const { world, port } = await gateway(t);
  world.proxy.answer = (req, res) => res.writeHead(429, { 'retry-after': '7', 'x-internal': `127.0.0.1:${world.proxy.port}` }).end('slow');
  const answer = await ask(port);
  assert.deepEqual([answer.status, answer.text, answer.headers['retry-after']], [429, 'slow', '7']);
  assert.equal(answer.headers['x-internal'], `127.0.0.1:${world.proxy.port}`, 'the gateway filters nothing on the way back');
});
