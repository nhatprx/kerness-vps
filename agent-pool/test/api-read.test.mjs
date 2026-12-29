// Every GET endpoint in demo mode: status, content type and the names of the fields.
import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import { mkdirSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import { request } from 'node:http';
import { ROOT } from './support/app-server.mjs';
import { apiWorld, assertKeys } from './support/api-world.mjs';
import { placeEditor, PRODUCTS } from './support/made-up-editor.mjs';

const JSON_TYPE = 'application/json; charset=utf-8';
let w;

// An editor in the throwaway home, so that the list of editors is never empty.
function editorFolder({ env }) {
  mkdirSync(env.AP_EDITOR_ROOTS);
  placeEditor(env.AP_EDITOR_ROOTS, PRODUCTS.vscode);
}

before(async () => {
  w = await apiWorld({ demo: true, prepare: editorFolder, config: {
    proxy: { apiKey: 'tc-test-key-123456', clientKeys: [{ name: 'laptop', key: 'apd-made-up', scope: 'inference' }] },
  } });
});
after(() => w?.close());

async function json(path) {
  const r = await w.raw({ path });
  assert.equal(r.status, 200, path);
  assert.equal(r.headers['content-type'], JSON_TYPE, path);
  assert.equal(r.headers['cache-control'], 'no-store', path);
  assert.equal(r.headers['x-content-type-options'], 'nosniff', path);
  assert.equal(r.headers['referrer-policy'], 'no-referrer', path);
  return JSON.parse(r.text);
}

test('GET / and /index.html carry the token, without asking for one', async () => {
  for (const path of ['/', '/index.html', '/?x=1']) {
    const r = await w.raw({ path, headers: { 'x-ui-token': undefined } });
    assert.equal(r.status, 200);
    assert.equal(r.headers['content-type'], 'text/html; charset=utf-8');
    assert.equal(r.headers['cache-control'], 'no-store');
    assert(r.text.includes(`const TOKEN = '${w.token}'`), path);
    assert(!r.text.includes('__UI_TOKEN__'), path);
  }
});

test('logo and favicon', async () => {
  const logo = readFileSync(join(ROOT, 'assets', 'logo.svg'), 'utf8');
  for (const path of ['/logo.svg', '/favicon.svg', '/favicon.ico']) {
    const r = await w.raw({ path, headers: { 'x-ui-token': undefined } });
    assert.equal(r.status, 200, path);
    assert.equal(r.headers['content-type'], 'image/svg+xml', path);
    assert.equal(r.headers['cache-control'], 'no-cache', path);
    assert.equal(r.headers['content-security-policy'], "default-src 'none'; style-src 'unsafe-inline'; sandbox", path);
    assert.match(r.text, /<svg/, path);
    if (path === '/logo.svg') assert.equal(r.text, logo);
    else assert.match(r.text, /<svg[^>]*><style>@media \(prefers-color-scheme: dark\) \{ path \{ fill: white \} \}<\/style>/, 'white on dark');
  }
});

test('fonts', async () => {
  const fonts = ['questrial-latin', 'questrial-latin-ext', 'questrial-vietnamese'];
  for (const name of fonts) {
    const r = await w.raw({ path: `/fonts/${name}.woff2`, headers: { 'x-ui-token': undefined } });
    assert.equal(r.status, 200, name);
    assert.equal(r.headers['content-type'], 'font/woff2');
    assert.equal(r.headers['cache-control'], 'max-age=86400');
    assert(r.text.startsWith('wOF2'), name);
  }
});

function checkAccounts(accounts) {
  const names = 'index id name email type provider tier mirrored priority disabled cordoned endsAt routing live quota quotaSource';
  for (const a of accounts) assertKeys(a, names, a.name);
  const live = 'active status unavailable error sessions requests tokens lastUsed rateLimitedUntil recentModels';
  for (const a of accounts) assertKeys(a.live, live, a.name);
  const quota = 'h5 h5Reset h5At d7 d7Reset d7At sonnet sonnetReset sonnetAt fable fableReset fableAt seenAt';
  for (const a of accounts.filter(x => x.quota)) assertKeys(a.quota, quota, a.name);
  assert.deepEqual(accounts.map(a => a.name), ['a@example.com', 'b@example.com', 'c@example.com', 'api-1', 'e@example.com']);
  assert.equal(accounts[3].routing, 'socks5h://demo:***@proxy.example.com:1080', 'password masked');
  assert.deepEqual(accounts.map(a => a.quotaSource), ['live', 'live', 'live', 'live', 'live']);
  assert.equal(accounts[3].quota, null, 'an API key has no quota');
}

test('GET /api/overview', async () => {
  const o = await json('/api/overview');
  assertKeys(o, 'demo configPath cliEntry runLine platform desktop port up managed pid startedAt settings accounts '
    + 'current currents stopped autoOrder awake sessions remote warm activity', 'overview');
  assert.deepEqual([o.demo, o.up, o.managed, o.pid, o.startedAt, o.autoOrder, o.desktop], [true, true, false, null, null, false, false]);
  assertKeys(o.settings, 'threshold distribute scoring expiry probe warmup warmupSchedule stop routes', 'settings');
  assertKeys(o.settings.stop, 'mode accounts', 'stop');
  assertKeys(o.awake, 'wanted active supported', 'awake');
  assertKeys(o.sessions, 'active known', 'sessions');
  assertKeys(o.remote, 'enabled hostname connected running error', 'remote');
  assertKeys(o.activity, 'start perMinute', 'activity');
  assert.equal(o.activity.perMinute.length, 60);
  checkAccounts(o.accounts);
});

test('GET /api/rules', async () => {
  assert.deepEqual(await json('/api/rules'), { files: [], maxBytes: 65536, updatedAt: null, readOnly: true });
});

test('GET /api/remote', async () => {
  const r = await json('/api/remote');
  assertKeys(r, 'demo installed signedIn tunnel enabled hostname connected running error busy loginUrl log devices', 'remote');
  assert.deepEqual([r.demo, r.signedIn, r.tunnel, r.enabled, r.running, r.busy, r.loginUrl], [true, false, null, false, false, null, null]);
  assert.equal(r.devices.length, 1);
  assertKeys(r.devices[0], 'name createdAt weeklyUsd spentUsd requests tokens lastUsed', 'device');
});

test('GET /api/telegram', async () => {
  const t = await json('/api/telegram');
  assertKeys(t, 'demo bot linked chatName error send all alerts prompts control link chats reachesEditors'
    + ' editorProblem setsEditors setupProblem', 'telegram');
  assert.deepEqual([t.demo, t.linked, t.link, t.error], [true, false, null, null]);
  assert.equal(t.chats.length, 3);
  for (const c of t.chats) assertKeys(c, 'id agent where project title active lastSeen label followed', 'chat');
});

test('GET /api/ide', async () => {
  const r = await json('/api/ide');
  assertKeys(r, 'demo port ides supported', 'ide');
  assert.equal(r.demo, true);
  assert(r.ides.some(i => i.id === 'vscode'));
  for (const i of r.ides) assertKeys(i, 'id name cli running switching extension signIn settingsPath state current restorable error', i.id);
});

test('GET /api/jobs/:id/stream of a finished job', async () => {
  const { body } = await w.post('/api/run', { args: ['switch', 'b@example.com'] });
  const r = await w.raw({ path: `/api/jobs/${body.id}/stream` });
  assert.equal(r.status, 200);
  assert.equal(r.headers['content-type'], 'text/event-stream');
  assert.equal(r.headers['cache-control'], 'no-store');
  assert.deepEqual(await w.events(body.id), [{ t: '[demo] Now preferring "b@example.com"\n' }, { exit: 0 }]);
  assert.equal((await w.get('/api/overview')).body.current, 'b@example.com');
  assert.deepEqual(await w.get('/api/jobs/999/stream'), { status: 404, body: { error: 'no job' } });
});

// Nothing has been written by the demo proxy, so not even the headers are sent.
test('GET /api/proxy/stream stays silent while the proxy has no output', async () => {
  const answered = await new Promise(resolve => {
    const req = request(`${w.url}/api/proxy/stream?token=${w.token}`, { agent: false }, () => done(true));
    const timer = setTimeout(() => done(false), 1500);
    function done(value) {
      clearTimeout(timer);
      req.destroy();
      resolve(value);
    }
    req.on('error', () => {});
    req.end();
  });
  assert.equal(answered, false);
});
