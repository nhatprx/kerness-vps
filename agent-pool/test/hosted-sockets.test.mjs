// On a server: what the app listens on, and who gets through to the proxy.
import { after, before, test } from 'node:test';
import assert from 'node:assert/strict';
import { readdirSync, readFileSync, statSync, writeFileSync } from 'node:fs';
import { ACCOUNT, ask, hostedWorld, POOL_KEY } from './support/hosted-world.mjs';
import { exited, freePort } from './support/cleanup.mjs';
import { until } from './support/wait.mjs';

const mode = file => (statSync(file).mode & 0o777).toString(8);
const UPGRADE = { connection: 'Upgrade', upgrade: 'websocket' };
let w;

before(async () => {
  const other = await freePort();
  w = await hostedWorld({
    config: { proxy: { port: other, apiKey: POOL_KEY, trustLoopback: true }, accounts: [ACCOUNT] },
    prepare: ({ pageSocket, shareSocket }) => {
      for (const file of [pageSocket, shareSocket]) writeFileSync(file, 'left behind');
    },
  });
  await w.up();
});
after(() => w?.close());

/** The ports on which the processes of this app listen. */
function ports() {
  const mine = new Set(), parents = new Map();
  for (const pid of readdirSync('/proc').filter(n => /^\d+$/.test(n))) {
    try { parents.set(pid, readFileSync(`/proc/${pid}/stat`, 'utf8').replace(/.*\) /, '').split(' ')[1]); } catch { /* it ended */ }
  }
  const isOurs = pid => pid === String(w.child.pid) || (parents.has(pid) && isOurs(parents.get(pid)));
  for (const pid of parents.keys()) {
    if (!isOurs(pid)) continue;
    const inodes = readdirSync(`/proc/${pid}/fd`).map(fd => {
      try { return readlink(`/proc/${pid}/fd/${fd}`).match(/^socket:\[(\d+)\]/)?.[1]; } catch { return null; }
    });
    for (const table of ['tcp', 'tcp6']) {
      for (const line of readFileSync(`/proc/${pid}/net/${table}`, 'utf8').trim().split('\n').slice(1)) {
        const f = line.trim().split(/\s+/), [address, port] = f[1].split(':');
        if (f[3] === '0A' && inodes.includes(f[9])) mine.add(`${address} ${parseInt(port, 16)}`);
      }
    }
  }
  return [...mine];
}
const { readlinkSync: readlink } = await import('node:fs');

test('the page is for its group, the way in for devices for everybody, and a file left behind is replaced', () => {
  assert.equal(mode(w.pageSocket), '660');
  assert.equal(mode(w.shareSocket), '666');
  assert(statSync(w.pageSocket).isSocket() && statSync(w.shareSocket).isSocket());
});

test('the only port is the one of the proxy, on this computer', { skip: process.platform !== 'linux' }, () => {
  assert.deepEqual(ports(), [`0100007F ${w.port}`]);
});

test('a config from another computer asks for a key and has the right port, and keeps its accounts', () => {
  const { proxy, accounts } = w.config();
  assert.equal(proxy.trustLoopback, false);
  assert.equal(proxy.port, w.port);
  assert.equal(proxy.apiKey, POOL_KEY);
  assert.equal(accounts.length, 1);
  assert.equal(accounts[0].refreshToken, ACCOUNT.refreshToken);
});

test('a device gets through at once with its key, and no longer once it was revoked', async () => {
  const key = await w.device('Laptop');
  const r = await w.message(key);
  assert.equal(r.status, 200, r.text);
  assert.equal(JSON.parse(r.text).by, 'Bearer access-a');
  assert.equal((await w.message(key, { place: w.port })).status, 200, 'also at the proxy itself, for the terminal');
  assert.deepEqual((await w.get('/api/remote')).body.devices.map(d => d.name), ['Laptop']);
  assert.equal((await w.post('/api/remote/device-remove', { name: 'Laptop' })).status, 200);
  assert.equal((await w.message(key)).status, 401);
  assert.equal((await w.message(key, { place: w.port })).status, 401, 'the proxy knows as well');
});

test('without a key of a device nobody gets through, neither with a request nor with an upgrade', async () => {
  for (const key of [null, 'apd-made-up', POOL_KEY, '__proto__']) {
    for (const headers of [{}, UPGRADE]) {
      const r = await w.message(key, { method: headers.upgrade ? 'GET' : 'POST', body: undefined, headers });
      assert.equal(r.status, 401, `${key} ${JSON.stringify(headers)}`);
    }
  }
  assert.equal((await w.message(null, { headers: { authorization: `Bearer ${POOL_KEY}` } })).status, 401);
  assert.equal((await w.message(null, { place: w.port })).status, 401, 'a program of this computer without a key');
});

test('the control routes are closed for devices, however they are written', async () => {
  const key = await w.device('Tablet');
  const paths = [
    '/teamclaude/status', '/teamclaude/reload', '//teamclaude/status', '/./teamclaude/status', '/x/../teamclaude/status',
    '/%74eamclaude/status', '/TeamClaude/status', '/teamclaude%2fstatus', '/teamclaude/status?x=1',
  ];
  for (const path of paths) {
    const r = await ask(w.shareSocket, path, { headers: { 'x-api-key': key } });
    assert([400, 403].includes(r.status), `${path}: ${r.status} ${r.text}`);
    // An upgrade is refused, or broken off.
    const up = await ask(w.shareSocket, path, { headers: { 'x-api-key': key, ...UPGRADE } }).catch(e => ({ status: e.code, text: '' }));
    assert([400, 403, 404, 'ECONNRESET'].includes(up.status) && !/account/.test(up.text), `${path}: ${up.status} ${up.text}`);
  }
  await assert.rejects(ask(w.shareSocket, '\\teamclaude\\status', { headers: { 'x-api-key': key } }), { code: 'ECONNRESET' }, 'not even an address');
  const direct = await ask(w.port, '/teamclaude/status', { headers: { 'x-api-key': key } });
  assert([401, 403].includes(direct.status), `at the proxy itself: ${direct.status}`);
});

test('the accounts do nothing for a device but answer its requests to a model', async () => {
  const key = await w.device('Phone');
  for (const place of [w.shareSocket, w.port]) {
    // The stand-in for the provider would answer the first ones.
    for (const [path, status] of [['/api/oauth/profile', 404], ['//api/oauth/profile', 400], ['/%2fapi/oauth/profile', 400], ['/v1/files', 404],
      ['//v1/code/sessions', 400], ['/v1/messages/batches', 404], ['/api/claude_code/user_settings', 404]]) {
      const r = await ask(place, path, { headers: { 'x-api-key': key } });
      assert.equal(r.status, status, `${path}: ${r.text}`);
      assert.match(JSON.parse(r.text).error.message, /^Agent Pool: /);
    }
    assert.equal((await w.message(key, { place, path: '/v1/messages?beta=true' })).status, 200);
  }
});

test('the address the VPS gives is kept, also after a restart, and nothing else is taken for one', async () => {
  const address = async () => (await w.overview()).remote.hostname;
  assert.equal(await address(), null);
  assert.equal((await w.post('/api/remote/address', { hostname: 'pool.example.com' })).status, 200);
  assert.equal(await address(), 'pool.example.com');
  for (const hostname of ['', 'Pool.example.com', 'https://pool.example.com', 'a b', 'x"y', 'a'.repeat(254), 7, undefined, ['a']]) {
    const r = await w.post('/api/remote/address', { hostname });
    assert.equal(r.status, 409, JSON.stringify(hostname));
    assert.match(r.body.error, /Not a host name/);
  }
  await w.restart();
  assert.equal(await address(), 'pool.example.com');
  assert.equal((await w.post('/api/remote/address', { hostname: null })).status, 200);
  assert.equal(await address(), null);
});

test('it does not start without the places of its sockets', async () => {
  const { AP_PAGE_SOCKET: _, ...env } = w.env, whole = w.env;
  await w.stop();
  w.said = '';
  w.env = env;
  const child = w.launch();
  await until('the end', () => exited(child));
  assert.notEqual(child.exitCode, 0);
  assert.match(w.said, /AP_HOSTED=1 needs AP_PAGE_SOCKET/);
  w.env = whole;
});
