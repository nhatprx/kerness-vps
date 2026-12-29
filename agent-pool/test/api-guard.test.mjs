// Who is let in: token, Host, Origin; and what unknown paths and methods get.
import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import { apiWorld, brief } from './support/api-world.mjs';

const NONE = { 'x-ui-token': undefined };
const READS = ['/api/overview', '/api/rules', '/api/remote', '/api/telegram', '/api/ide', '/api/jobs/1/stream', '/api/proxy/stream'];
const WRITES = [
  '/api/run', '/api/capture', '/api/accounts/order', '/api/accounts/auto-order', '/api/stop-rule', '/api/awake', '/api/rules',
  '/api/proxy/start', '/api/proxy/stop', '/api/jobs/1/stdin', '/api/jobs/1/kill',
];
let w;

before(async () => { w = await apiWorld(); });
after(() => w?.close());

const ask = async (method, path, headers) => brief(await w.raw({ method, path, headers, body: method === 'POST' ? '{}' : undefined }));
const all = [...READS.map(p => ['GET', p]), ...WRITES.map(p => ['POST', p])];

test('a missing or wrong token is refused', async () => {
  const wrong = w.token.slice(0, -1) + (w.token.endsWith('A') ? 'B' : 'A');
  for (const headers of [NONE, { 'x-ui-token': wrong }, { 'x-ui-token': 'short' }]) {
    for (const [method, path] of all) {
      assert.deepEqual(await ask(method, path, headers), { status: 401, body: { error: 'token' } }, `${method} ${path}`);
    }
  }
  assert.equal((await ask('GET', `/api/rules?token=${wrong}`, NONE)).status, 401);
});

test('the token is also taken from the address, and the header wins', async () => {
  assert.equal((await ask('GET', `/api/rules?token=${w.token}`, NONE)).status, 200);
  assert.equal((await ask('POST', `/api/awake?token=${w.token}`, NONE)).status, 200);
  assert.equal((await ask('GET', `/api/rules?token=${w.token}`, { 'x-ui-token': 'wrong' })).status, 401);
});

test('a foreign Host is refused before anything else', async () => {
  const port = new URL(w.url).port;
  const refused = { status: 403, body: { error: 'bad host' } };
  for (const host of ['example.com', `example.com:${port}`, '127.0.0.1', `127.0.0.1:${Number(port) + 1}`, `[::1]:${port}`]) {
    for (const [method, path] of [...all, ['GET', '/'], ['GET', '/logo.svg'], ['GET', '/nothing']]) {
      assert.deepEqual(await ask(method, path, { host }), refused, `${host} ${method} ${path}`);
    }
  }
  assert.equal((await ask('GET', '/api/rules', { host: `localhost:${port}` })).status, 200);
  assert.equal((await ask('GET', '/api/rules', { host: `LOCALHOST:${port}` })).status, 403);
});

// Odd: the Origin is not looked at. Only the token keeps another page out.
test('a foreign Origin is not refused when the token is right', async () => {
  const origin = { origin: 'https://example.com' };
  assert.equal((await ask('GET', '/api/rules', origin)).status, 200);
  assert.deepEqual(await w.post('/api/awake', { on: false }, origin), { status: 200, body: { ok: true } });
  assert.equal((await w.post('/api/rules', { files: [] }, origin)).status, 200);
  const r = await w.raw({ path: '/api/rules', headers: origin });
  assert.equal(r.headers['access-control-allow-origin'], undefined, 'the answer is not shared with that page');
  assert.equal((await ask('OPTIONS', '/api/rules', { ...origin, ...NONE })).status, 401, 'no preflight is answered');
});

test('unknown paths and methods', async () => {
  const notFound = { status: 404, body: { error: 'not found' } };
  const outside = [['GET', '/nothing'], ['POST', '/'], ['GET', '/fonts/x.woff2'], ['POST', '/logo.svg'], ['GET', '/api']];
  for (const [method, path] of outside) assert.deepEqual(await ask(method, path, NONE), notFound, `${method} ${path}`);
  const inside = [
    ['GET', '/api/nothing'], ['GET', '/api/overview/'], ['GET', '/api/run'], ['GET', '/api/awake'], ['POST', '/api/overview'],
    ['PUT', '/api/rules'], ['DELETE', '/api/rules'], ['OPTIONS', '/api/overview'], ['POST', '/api/jobs/x/kill'],
    ['GET', '/api/jobs/1/stdin'], ['POST', '/api/proxy/stream'], ['POST', '/api/remote/nothing'],
    ['POST', '/api/telegram/nothing'], ['POST', '/api/ide/nothing'],
  ];
  for (const [method, path] of inside) {
    assert.deepEqual(await ask(method, path), notFound, `${method} ${path}`);
    assert.equal((await ask(method, path, NONE)).status, 401, `${method} ${path} without token`);
  }
  assert.equal((await w.raw({ method: 'HEAD', path: '/' })).status, 404);
});
