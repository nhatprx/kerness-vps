// Device keys from end to end: the gateway in front of the real proxy of the engine, whose upstream is a stand-in on
// this computer. What the gateway lets through, the proxy still has to judge.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { createServer } from 'node:http';
import { createConnection } from 'node:net';
import { existsSync, readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { pathToFileURL } from 'node:url';
import { freePort, listen, stop, track } from './support/cleanup.mjs';
import { ask, DEVICE_KEY, ENGINE, openGateway, POOL_KEY, raw, remoteWorld, upgradeText, WEBSOCKET } from './support/remote-world.mjs';
import { until } from './support/wait.mjs';

const GUARD = pathToFileURL(join(ENGINE, '..', 'test', 'support', 'no-internet.mjs')).href;
const open = port => new Promise(done => {
  const socket = createConnection(port, '127.0.0.1', () => done(true) || socket.destroy());
  socket.on('error', () => done(false));
});

async function startEngine(t, world, upstream) {
  const port = await freePort();
  const config = world.config();
  Object.assign(config, { upstream, autoUpdate: false, accounts: [{ name: 'A', type: 'apikey', apiKey: 'made-up-account', upstream }] });
  config.proxy.port = port;
  writeFileSync(world.configFile, JSON.stringify(config));
  const env = {
    ...process.env, TEAMCLAUDE_CONFIG: world.configFile, TEAMCLAUDE_DISABLE_AUTOUPDATE: '1', NO_COLOR: '1',
    REFUSED_LOG: join(world.data, 'refused'),
  };
  const child = track(spawn(process.execPath, ['--import', GUARD, join(ENGINE, 'src', 'index.js'), 'server', '--headless'],
    { cwd: world.data, env, stdio: 'ignore' }));
  t.after(() => stop(child));
  await until('the proxy', () => open(port), 30_000);
  world.port = port;
}

async function engineWorld(t) {
  const asked = [];
  const upstream = createServer((req, res) => {
    asked.push(req.url);
    res.writeHead(200, { 'content-type': 'application/json' }).end('{"from":"upstream"}');
  });
  const stand = await listen(upstream);
  t.after(stand.close);
  const world = await remoteWorld(t);
  await startEngine(t, world, stand.url);
  t.after(() => {
    const log = join(world.data, 'refused');
    assert.equal(existsSync(log) ? readFileSync(log, 'utf8') : '', '', 'nothing tried to leave this computer');
  });
  return { world, asked, port: await openGateway(world) };
}

const BODY = { headers: { 'content-type': 'application/json' }, body: '{"model":"m","max_tokens":1,"messages":[]}' };
const spent = answer => assert.deepEqual([answer.status, answer.text], [200, '{"from":"upstream"}']);
const denied = answer => {
  assert.equal(answer.status, 401);
  assert.equal(JSON.parse(answer.text).error.message, 'Invalid proxy API key');
  assert(!answer.text.includes(DEVICE_KEY) && !answer.text.includes(POOL_KEY) && !answer.text.includes('127.0.0.1'));
};

test('a right key is served; wrong, missing and removed keys are not', async t => {
  const { world, asked, port } = await engineWorld(t);
  spent(await ask(port, BODY));
  denied(await ask(port, { ...BODY, key: 'apd-wrong' }));
  denied(await ask(port, { ...BODY, key: `${DEVICE_KEY}x` }));
  assert.equal((await ask(port, { ...BODY, key: null })).status, 401);
  assert.equal(asked.length, 1);
  assert.match((await raw(port, upgradeText(WEBSOCKET, ['x-api-key: apd-wrong']))).text, /^HTTP\/1\.1 401/);
  const { key } = await world.remote.addDevice({ name: 'phone' });
  spent(await ask(port, { ...BODY, key }));
  await world.remote.removeDevice('phone');
  denied(await ask(port, { ...BODY, key }));
  spent(await ask(port, BODY));
});

// Path, then what the gateway answers to everybody, and the proxy itself to the key of the pool.
const SPELLINGS = [['//teamclaude/status', 403, 404], ['/%74eamclaude/status', 403, 404], ['/teamclaude%2Fstatus', 403, 404],
  ['/%74eamrouter/reload', 403, 404], ['/teamclaude%5Cstatus', 403, 404], ['/v1/../teamclaude/status', 400, 400],
  ['/./teamclaude/status', 400, 400]];

test('other spellings of a control route give nothing to a device, nor to the key of the pool', async t => {
  const { world, asked, port } = await engineWorld(t);
  for (const [path, gateway, itself] of SPELLINGS) {
    for (const [place, key, status] of [[port, DEVICE_KEY, gateway], [port, POOL_KEY, gateway], [world.port, DEVICE_KEY, gateway], [world.port, POOL_KEY, itself]]) {
      const answer = await ask(place, { path, method: 'GET', key });
      assert.equal(answer.status, status, `${path} ${key}`);
      assert(!/"accounts"|"caller"/.test(answer.text), `${path}: ${answer.text}`);
    }
  }
  assert.deepEqual(asked, []);
});

// The proxy takes an absolute address as a request to fetch it. It refuses this computer; a machine of the local
// network it would fetch (engine/src/forward-target.js), which is not tried here.
test('an absolute address of this computer is refused by the proxy, and any by the gateway', async t => {
  const { world, port } = await engineWorld(t);
  for (const host of [`127.0.0.1:${world.port}`, `localhost:${world.port}`, '[::1]:1', '0.0.0.0:1']) {
    const path = `http://${host}/teamclaude/status`;
    assert.equal((await ask(port, { path, method: 'GET' })).status, 400, host);
    assert.equal((await ask(world.port, { path, method: 'GET' })).status, 400, host);
    const answer = await ask(world.port, { path, method: 'GET', key: POOL_KEY });
    assert.equal(answer.status, 403, host);
    assert.equal(JSON.parse(answer.text).error.type, 'permission_error');
  }
});
