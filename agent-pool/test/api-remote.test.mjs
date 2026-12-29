// The API of remote access. Nothing here downloads, starts cloudflared or opens a browser.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { apiWorld, checkUnreadable } from './support/api-world.mjs';
import { putStandIn } from './support/stand-in.mjs';

const ACTIONS = ['install', 'login', 'setup', 'enable', 'disable', 'remove', 'signout', 'cancel', 'device-add', 'device-remove'];
const OK = { status: 200, body: { ok: true } };
const refused = error => ({ status: 409, body: { error } });
const DEMO = refused('Demo mode: remote access is disabled.');
const BAD_HOST = refused('Enter a full host name, for example pool.example.com.');
const BAD_NAME = refused('Use 1–40 letters, digits, spaces, dots, dashes or underscores.');

const SAVED_TUNNEL = JSON.stringify({ enabled: false, hostname: 'pool.example.com', tunnelId: 't', tunnelName: 'n' });

// A cloudflared that only notes that it ran.
function fakeBinary({ data }) {
  const remote = join(data, 'remote');
  mkdirSync(remote, { recursive: true });
  if (process.platform === 'win32') {
    const script = join(remote, 'cloudflared.cjs');
    writeFileSync(script, `require('node:fs').writeFileSync(${JSON.stringify(join(data, 'cloudflared-ran'))}, '')`);
    return putStandIn(join(remote, 'cloudflared.exe'), script);
  }
  writeFileSync(join(remote, 'cloudflared'), `#!/bin/sh\ntouch "${data}/cloudflared-ran"\n`, { mode: 0o755 });
}

async function inWorld(options, run) {
  const w = await apiWorld(options);
  try {
    await run(w);
  } finally {
    await w.close();
  }
}

async function checkNullInDemo(w) {
  for (const action of ['install', 'login', 'remove', 'signout', 'enable', 'disable']) {
    assert.deepEqual(await w.post(`/api/remote/${action}`, 'null'), DEMO, action);
  }
  // Odd: these read a field of the body before they look at demo mode.
  for (const action of ['setup', 'device-add', 'device-remove']) {
    const r = await w.post(`/api/remote/${action}`, 'null');
    assert.equal(r.status, 409, action);
    assert.match(r.body.error, /Cannot (read properties of null|destructure)/, action);
  }
}

test('demo mode: bad bodies and the refusal of each action', () => inWorld({ demo: true }, async w => {
  for (const action of ACTIONS) await checkUnreadable(w, `/api/remote/${action}`);
  for (const action of ACTIONS.filter(a => a !== 'cancel')) {
    for (const body of ['', '{}', '[]', '{"hostname":1,"name":[]}']) {
      assert.deepEqual(await w.post(`/api/remote/${action}`, body), DEMO, `${action} ${body}`);
    }
  }
  // Odd: cancel is not refused in demo mode.
  assert.deepEqual(await w.post('/api/remote/cancel', 'null'), OK);
  await checkNullInDemo(w);
}));

async function checkHostNames(w) {
  for (const body of ['', '{}', '[]', '{"hostname":1}', { hostname: 'nodots' }]) {
    const text = typeof body === 'string' ? body : JSON.stringify(body);
    assert.deepEqual(await w.post('/api/remote/setup', text), BAD_HOST, text);
  }
  const signIn = refused('Sign in to Cloudflare first.');
  assert.deepEqual(await w.post('/api/remote/setup', { hostname: 'https://Pool.example.com/x' }), signIn);
  const nothing = await w.post('/api/remote/setup', 'null');
  assert.equal(nothing.status, 409);
  assert.match(nothing.body.error, /Cannot read properties of null/);
}

test('without a tunnel: setup, enable, disable, cancel, remove and signout', () => inWorld({}, async w => {
  await checkHostNames(w);
  assert.deepEqual(await w.post('/api/remote/enable', {}), refused('Set up the tunnel first.'));
  assert.deepEqual(await w.post('/api/remote/disable', 'null'), OK);
  assert.deepEqual(w.stored('remote/remote.json'), { enabled: false, hostname: null, tunnelId: null, tunnelName: null });
  assert.deepEqual(await w.post('/api/remote/cancel', {}), OK);
  assert.deepEqual(await w.post('/api/remote/remove', {}), { status: 202, body: { ok: true } });
  assert.deepEqual(await w.post('/api/remote/signout', {}), OK);
  assert.match((await w.get('/api/remote')).body.log, /signed out of Cloudflare/);
}));

function signedInWithTunnel(world) {
  fakeBinary(world);
  const remote = join(world.data, 'remote');
  writeFileSync(join(remote, 'remote.json'), SAVED_TUNNEL);
  mkdirSync(join(remote, 'home', '.cloudflared'), { recursive: true });
  writeFileSync(join(remote, 'home', '.cloudflared', 'cert.pem'), 'made up');
}

test('signed in: login does nothing, signout wants the tunnel gone', () => inWorld({ prepare: signedInWithTunnel }, async w => {
  assert.deepEqual(await w.post('/api/remote/login', {}), { status: 202, body: { ok: true } });
  assert.match((await w.get('/api/remote')).body.log, /already signed in/);
  assert.deepEqual(await w.post('/api/remote/signout', {}), refused('Remove the tunnel first.'));
  assert(existsSync(join(w.data, 'remote', 'home', '.cloudflared', 'cert.pem')));
  assert(!existsSync(join(w.data, 'cloudflared-ran')));
}));

// Without a certificate nothing is deleted at Cloudflare, only here.
function tunnelOnly({ data }) {
  const remote = join(data, 'remote');
  mkdirSync(remote, { recursive: true });
  writeFileSync(join(remote, 'remote.json'), SAVED_TUNNEL);
  writeFileSync(join(remote, 'tunnel.json'), '{}');
}

test('a tunnel is removed from this computer', () => inWorld({ prepare: tunnelOnly }, async w => {
  assert.deepEqual(await w.post('/api/remote/remove', {}), { status: 202, body: { ok: true } });
  await w.until('removed', () => !existsSync(join(w.data, 'remote', 'tunnel.json')));
  await w.until('stored', () => w.stored('remote/remote.json').tunnelId === null);
}));

const clientKeys = w => JSON.parse(readFileSync(join(w.data, 'agent-pool.json'), 'utf8')).proxy.clientKeys ?? [];

test('devices are added and removed', () => inWorld({}, async w => {
  const add = body => w.post('/api/remote/device-add', body);
  for (const body of ['', '{}', '[]', { name: 'a/b' }, { name: 'a'.repeat(41) }]) assert.deepEqual(await add(body), BAD_NAME);
  for (const weeklyUsd of [0, -1, 'lots']) {
    assert.deepEqual(await add({ name: 'laptop', weeklyUsd }), refused('The weekly limit must be at least 0.01 USD, or empty for none.'));
  }
  assert.match((await add('null')).body.error, /destructure/);
  const made = await add({ name: ' laptop ', weeklyUsd: '2.5' });
  assert.equal(made.status, 200);
  assert.deepEqual(Object.keys(made.body), ['name', 'key']);
  assert.match(made.body.key, /^apd-[\w-]{32}$/);
  assert.deepEqual(clientKeys(w).map(k => [k.name, k.key, k.scope, k.weeklyUsd]), [['laptop', made.body.key, 'inference', 2.5]]);
  assert.deepEqual(await add({ name: 'laptop' }), refused('A device named "laptop" already exists.'));
  assert.deepEqual(await w.post('/api/remote/device-remove', {}), refused('No device named "".'));
  assert.match((await w.post('/api/remote/device-remove', 'null')).body.error, /Cannot read properties of null/);
  assert.deepEqual(await w.post('/api/remote/device-remove', { name: 'laptop' }), OK);
  assert.deepEqual(clientKeys(w), []);
}));
