// Devices of remote access (their keys in the proxy's config), what the page is shown, demo mode and the download.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { randomBytes } from 'node:crypto';
import { existsSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { ask, DEVICE_KEY, openGateway, POOL_KEY, remoteWorld } from './support/remote-world.mjs';

test('a new device gets a key of its own, is saved for inference only, and the proxy is told', async t => {
  const world = await remoteWorld(t);
  const { name, key } = await world.remote.addDevice({ name: '  Ann phone ', weeklyUsd: '2.5' });
  assert.equal(name, 'Ann phone');
  assert.match(key, /^apd-[A-Za-z0-9_-]{32}$/);
  const saved = world.config().proxy.clientKeys[1];
  assert.deepEqual([saved.name, saved.key, saved.scope, saved.weeklyUsd], ['Ann phone', key, 'inference', 2.5]);
  assert.deepEqual(world.proxy.requests.map(r => `${r.method} ${r.url}`), ['POST /teamclaude/reload']);
  await assert.rejects(world.remote.addDevice({ name: 'Ann phone' }), { message: 'A device named "Ann phone" already exists.' });
});

test('a name or a limit that will not do is refused and nothing is written', async t => {
  const world = await remoteWorld(t);
  const before = readFileSync(world.configFile, 'utf8');
  for (const name of ['', '   ', 'a'.repeat(41), 'a/b', 'a\nb', undefined]) {
    await assert.rejects(world.remote.addDevice({ name }), /^Error: Use 1.40 letters/);
  }
  for (const weeklyUsd of [0, '0.001', -1, 'ten', Infinity]) {
    await assert.rejects(world.remote.addDevice({ name: 'x', weeklyUsd }), /^Error: The weekly limit must be at least 0\.01 USD/);
  }
  assert.equal(readFileSync(world.configFile, 'utf8'), before);
});

test('removing takes the key away; an unknown name is said; a proxy that is off is no matter', async t => {
  const world = await remoteWorld(t);
  world.port = null;
  await world.remote.removeDevice('laptop');
  assert.deepEqual(world.config().proxy.clientKeys, []);
  await assert.rejects(world.remote.removeDevice('laptop'), { message: 'No device named "laptop".' });
  await assert.rejects(world.remote.removeDevice(), { message: 'No device named "".' });
});

test('a config that cannot be read says so without any key', async t => {
  const world = await remoteWorld(t);
  writeFileSync(world.configFile, `{ "proxy": { "apiKey": "${POOL_KEY}", `);
  await assert.rejects(world.remote.addDevice({ name: 'x' }), e => !e.message.includes(POOL_KEY) && !e.message.includes('apd-'));
});

test('the page is shown the devices and their use, never a key', async t => {
  const status = {
    clients: { laptop: { requests: 3, inputTokens: 10, outputTokens: 5, lastUsed: 'then' } },
    clientLimits: [{ name: 'laptop', spentUsd: 1.25 }],
  };
  const world = await remoteWorld(t, { getStatus: async () => status });
  const view = await world.remote.view();
  assert.deepEqual(view.devices, [{
    name: 'laptop', createdAt: null, weeklyUsd: null, spentUsd: 1.25, requests: 3, tokens: 15, lastUsed: 'then',
  }]);
  assert.deepEqual([view.installed, view.signedIn, view.tunnel], [true, true, { id: 'tunnel-0', name: 'made-up' }]);
  const shown = JSON.stringify(view);
  assert(!shown.includes(DEVICE_KEY) && !shown.includes(POOL_KEY));
});

test('without a status the devices are listed with nothing known of their use', async t => {
  const world = await remoteWorld(t, { getStatus: async () => { throw new Error('off'); } });
  const [device] = (await world.remote.view()).devices;
  assert.deepEqual([device.name, device.requests, device.tokens, device.spentUsd], ['laptop', null, null, null]);
});

test('the tap sees the requests of a known device only', async t => {
  const seen = [];
  const tap = {
    open: request => {
      const one = { ...request, sent: '', got: '', ended: false };
      seen.push(one);
      return {
        body: d => { one.sent += d; },
        response: status => { one.status = status; },
        data: d => { one.got += d; },
        end: () => { one.ended = true; },
      };
    },
  };
  const world = await remoteWorld(t, { tap });
  const port = await openGateway(world);
  await ask(port, { key: 'apd-unknown', body: 'no' });
  await ask(port, { body: 'question' });
  assert.equal(seen.length, 1);
  const [one] = seen;
  assert.deepEqual([one.device, one.method, one.url, one.sent, one.status, one.got, one.ended],
    ['laptop', 'POST', '/v1/messages', 'question', 200, 'answered', true]);
  assert.equal(one.headers['x-api-key'], DEVICE_KEY, 'the key goes to the tap too');
});

test('demo mode changes nothing', async t => {
  const world = await remoteWorld(t, { demo: true, state: { enabled: true } });
  const calls = [
    () => world.remote.install(), () => world.remote.login(), () => world.remote.setup('pool.example.com'),
    () => world.remote.removeTunnel(), () => world.remote.signOut(), () => world.remote.enable(true),
    () => world.remote.addDevice({ name: 'x' }), () => world.remote.removeDevice('laptop'),
  ];
  for (const call of calls) await assert.rejects(call(), { message: 'Demo mode: remote access is disabled.' });
  assert.equal(world.calls().length, 0);
  assert.deepEqual([(await world.remote.view()).demo, world.remote.summary().running], [true, false]);
});

// A made-up download: fetch is replaced, so nothing is asked of anybody.
function download(t, response) {
  const asked = [];
  t.mock.method(globalThis, 'fetch', async url => {
    asked.push(url);
    return response;
  });
  return asked;
}
const bytes = buffer => ({ ok: true, arrayBuffer: async () => buffer });

// The program as it is published: packed for macOS, bare for Linux. Padded so that it is not "too small".
function published(dir, script) {
  const program = Buffer.concat([Buffer.from(script), randomBytes(1_200_000)]);
  if (process.platform !== 'darwin') return program;
  writeFileSync(join(dir, 'cloudflared'), program, { mode: 0o755 });
  spawnSync('tar', ['-czf', join(dir, 'made.tgz'), '-C', dir, 'cloudflared']);
  rmSync(join(dir, 'cloudflared'));
  return readFileSync(join(dir, 'made.tgz'));
}

const aScript = { skip: process.platform === 'win32' && 'the download is a script' };
test('a download that fails or is too small installs nothing', aScript, async t => {
  const world = await remoteWorld(t);
  rmSync(join(world.dir, 'cloudflared'));
  const asked = download(t, { ok: false, status: 404 });
  await assert.rejects(world.remote.install(), { message: 'Download failed: HTTP 404' });
  download(t, bytes(Buffer.from('a web page')));
  await assert.rejects(world.remote.install(), { message: 'Download failed: the file is too small to be cloudflared.' });
  assert(!existsSync(join(world.dir, 'cloudflared')));
  assert.match(asked[0], /^https:\/\/github\.com\/cloudflare\/cloudflared\/releases\/latest\/download\/cloudflared-/);
});

test('a download is installed if it runs, and removed if it does not', aScript, async t => {
  const world = await remoteWorld(t);
  rmSync(join(world.dir, 'cloudflared'));
  download(t, bytes(published(world.dir, '#!/bin/sh\nexit 1\n')));
  await assert.rejects(world.remote.install(), { message: 'The downloaded cloudflared does not run on this machine.' });
  assert(!existsSync(join(world.dir, 'cloudflared')));
  download(t, bytes(published(world.dir, '#!/bin/sh\necho made up 1.0\nexit 0\n')));
  await world.remote.install();
  assert(existsSync(join(world.dir, 'cloudflared')));
  assert.match((await world.remote.view()).log, /installed made up 1\.0/);
});
