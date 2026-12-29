// The Claude app's settings for a gateway, in a made-up home: what connecting writes, and what comes back.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { existsSync, lstatSync, mkdirSync, readdirSync, readFileSync, renameSync, statSync, symlinkSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { createClaudeApp } from '../src/server/claude-app.mjs';
import { ownHome } from './support/own-home.mjs';

const PORT = 45999;   // only written into made-up files
const THEIRS = '11111111-2222-4333-8444-555555555555';

function world({ port = PORT, used = true, files = {} } = {}) {
  const { home } = ownHome();
  process.env.LOCALAPPDATA = join(home, 'Local');
  const base = { darwin: join(home, 'Library', 'Application Support'), win32: process.env.LOCALAPPDATA }[process.platform]
    || process.env.XDG_CONFIG_HOME;
  const own = join(process.platform === 'win32' ? process.env.APPDATA : base, 'Claude'), dir = join(base, 'Claude-3p');
  const data = join(home, 'data'), managed = join(home, 'managed');
  mkdirSync(data);
  if (used) mkdirSync(own, { recursive: true });
  for (const [name, value] of Object.entries(files)) {
    mkdirSync(dirname(join(dir, name)), { recursive: true });
    writeFileSync(join(dir, name), typeof value === 'string' ? value : JSON.stringify(value));
  }
  const all = () => (existsSync(dir) ? Object.fromEntries(readdirSync(dir, { recursive: true })
    .filter(name => statSync(join(dir, name)).isFile()).map(name => [name, readFileSync(join(dir, name), 'utf8')])) : {});
  const make = at => createClaudeApp({ dataDir: data, port: async () => at, managedFiles: [managed], appFolders: [] });
  return { own, dir, data, managed, all, make, app: make(port), read: name => JSON.parse(readFileSync(join(dir, name), 'utf8')) };
}
const META = join('configLibrary', '_meta.json'), APP = 'claude_desktop_config.json', DEV = 'developer_settings.json';
const applied = w => w.read(join('configLibrary', `${w.read(META).appliedId}.json`));
const FEATURES = {
  claudeAiImport: { enabled: true, exportEnabled: true }, allowedEgressHosts: ['*'], builtinBrowserEnabled: true, artifactsEnabled: true,
  artifactsDesignEnabled: true, artifactsSlidesEnabled: true, artifactsDesignSystemsEnabled: true, autoModeEnabled: true,
  projectCoordinatorEnabled: true, iosSimulatorEnabled: true, isDesktopExtensionEnabled: true,
};
const stateOf = async w => (await w.app.status()).state;

test('connecting writes the gateway, what the app leaves off, Developer Mode and the mode, for the owner only', async () => {
  const w = world();
  assert.deepEqual(await w.app.status(), { installed: true, state: 'none', outdated: false, managed: false, error: null });
  await w.app.connect();
  assert.deepEqual(applied(w), {
    inferenceProvider: 'gateway', inferenceCredentialKind: 'static', inferenceGatewayAuthScheme: 'bearer',
    inferenceGatewayBaseUrl: `http://localhost:${PORT}`, inferenceGatewayApiKey: 'agent-pool', ...FEATURES,
  });
  assert.deepEqual([w.read(APP), w.read(DEV)], [{ deploymentMode: '3p' }, { allowDevTools: true }]);
  assert.match(w.read(META).appliedId, /^[a-f0-9-]{36}$/);
  assert.equal(await stateOf(w), 'connected');
  assert.deepEqual(readdirSync(w.own), [], 'the claude.ai folder is not touched');
  if (process.platform !== 'win32') {
    for (const name of Object.keys(w.all())) assert.equal(statSync(join(w.dir, name)).mode & 0o777, 0o600, name);
  }
  await w.app.disconnect();
  assert.deepEqual(Object.keys(w.all()), [META]);
  assert.deepEqual(w.read(META), { appliedId: '', entries: [] });
  assert.deepEqual([await stateOf(w), readdirSync(w.data)], ['none', []]);
});

const OWN = {
  [META]: { appliedId: THEIRS, entries: [{ id: THEIRS, name: 'Mine' }], more: 1 },
  [join('configLibrary', `${THEIRS}.json`)]: { inferenceProvider: 'gateway', inferenceGatewayBaseUrl: 'https://gateway.example.com' },
  [APP]: { deploymentMode: '1p', mcpServers: { a: { command: 'x' } } },
  [DEV]: { allowDevTools: false },
};
const parsed = w => Object.fromEntries(Object.entries(w.all()).map(([name, text]) => [name, JSON.parse(text)]));

test('what the user had is kept and comes back, also after connecting twice', async () => {
  const w = world({ files: OWN });
  await w.app.connect();
  await w.app.connect();
  assert.deepEqual(w.read(APP), { deploymentMode: '3p', mcpServers: { a: { command: 'x' } } });
  assert.equal(w.read(META).entries.length, 2);
  await w.app.disconnect();
  assert.deepEqual(parsed(w), OWN);
});

test('another gateway is told apart, and a new port is written anew', async () => {
  const w = world({ files: { ...OWN, [APP]: { deploymentMode: '3p' } } });
  assert.equal(await stateOf(w), 'other');
  await w.app.connect();
  const moved = w.make(PORT + 1);
  assert.equal((await moved.status()).state, 'other');
  await moved.connect();
  assert.equal(applied(w).inferenceGatewayBaseUrl, `http://localhost:${PORT + 1}`);
});

test('connected before a feature was added: connecting again adds it, and what the user turned off stays off', async () => {
  const w = world();
  await w.app.connect();
  assert.equal((await w.app.status()).outdated, false);
  const file = join(w.dir, 'configLibrary', `${w.read(META).appliedId}.json`);
  const { builtinBrowserEnabled: _, ...older } = applied(w), record = join(w.data, 'claude-app-state.json');
  // The record as it was before that feature: it names only what was offered.
  const { offered, ...rest } = JSON.parse(readFileSync(record, 'utf8'));
  writeFileSync(record, JSON.stringify({ ...rest, offered: offered.filter(name => name !== 'builtinBrowserEnabled') }));
  writeFileSync(file, JSON.stringify({ ...older, autoModeEnabled: false, inferenceGatewayApiKey: 'sealed', theirs: 1 }));
  assert.deepEqual([await stateOf(w), (await w.app.status()).outdated], ['connected', true]);
  await w.app.connect();
  assert.deepEqual(applied(w), { ...older, builtinBrowserEnabled: true, autoModeEnabled: false, theirs: 1 });
  assert.equal((await w.app.status()).outdated, false);
  await w.app.disconnect();
  assert.deepEqual(Object.keys(w.all()), [META]);
});

test('what the app took out since it was offered is not offered again', async () => {
  const w = world();
  await w.app.connect();
  const file = join(w.dir, 'configLibrary', `${w.read(META).appliedId}.json`);
  const { artifactsDesignEnabled: a, artifactsSlidesEnabled: b, autoModeEnabled: c, ...left } = applied(w);
  const chosen = { ...left, artifactsEnabled: false };
  writeFileSync(file, JSON.stringify(chosen));
  assert.equal((await w.app.status()).outdated, false);
  const moved = w.make(PORT + 1);
  await moved.connect();
  assert.deepEqual(applied(w), { ...chosen, inferenceGatewayBaseUrl: `http://localhost:${PORT + 1}` });
});

test('our entry pointed at another gateway since then: nothing of that one is kept', async () => {
  const w = world();
  await w.app.connect();
  const ours = applied(w), file = join(w.dir, 'configLibrary', `${w.read(META).appliedId}.json`);
  for (const url of ['https://gateway.example.com', 'http://localhost:4000']) {
    const { autoModeEnabled: _, ...theirs } = ours;
    writeFileSync(file, JSON.stringify({ ...theirs, inferenceGatewayBaseUrl: url, inferenceModels: ['x'], inferenceCustomHeaders: { k: 'v' } }));
    assert.equal(await stateOf(w), 'other');
    await w.app.connect();
    assert.deepEqual(applied(w), ours, url);
  }
});

test('connected by a version that recorded no features: all of them are new', async () => {
  const w = world();
  await w.app.connect();
  const file = join(w.dir, 'configLibrary', `${w.read(META).appliedId}.json`), full = applied(w);
  writeFileSync(file, JSON.stringify(Object.fromEntries(Object.entries(full).filter(([name]) => name.startsWith('inference')))));
  writeFileSync(join(w.data, 'claude-app-state.json'), '{"appliedId":""}');
  assert.equal((await w.app.status()).outdated, true);
  await w.app.connect();
  assert.deepEqual(applied(w), full);
});

test('allowed sites set under the earlier name of that setting stay the limit', async () => {
  const w = world();
  await w.app.connect();
  const file = join(w.dir, 'configLibrary', `${w.read(META).appliedId}.json`), { allowedEgressHosts: _, ...left } = applied(w);
  const limited = { ...left, coworkEgressAllowedHosts: ['a.example.com'] };
  writeFileSync(file, JSON.stringify(limited));
  writeFileSync(join(w.data, 'claude-app-state.json'), '{"appliedId":""}');
  assert.equal((await w.app.status()).outdated, false);
  await w.app.connect();
  assert.deepEqual(applied(w), limited);
});

test('a key the app has encrypted since then still counts as connected', async () => {
  const w = world();
  await w.app.connect();
  const file = join(w.dir, 'configLibrary', `${w.read(META).appliedId}.json`);
  writeFileSync(file, JSON.stringify({ ...applied(w), inferenceGatewayApiKey: 'sealed' }));
  assert.equal(await stateOf(w), 'connected');
});

test('a user who chose claude.ai in the app is not connected, and keeps that', async () => {
  const w = world();
  await w.app.connect();
  writeFileSync(join(w.dir, APP), '{"deploymentMode":"1p"}');
  assert.equal(await stateOf(w), 'none');
  await w.app.disconnect();
  assert.deepEqual(w.read(APP), { deploymentMode: '1p' });
});

test('a file that cannot be read stops it before anything is written', async () => {
  for (const name of [META, APP, DEV]) {
    for (const text of ['{ broken', '[]', 'null', '']) {
      const w = world({ files: { [name]: text } }), before = w.all();
      await assert.rejects(w.app.connect(), /could not be read\. Fix or delete it first\./);
      assert.deepEqual([w.all(), readdirSync(w.data)], [before, []], `${name} ${text}`);
      assert.match((await w.app.status()).error, /could not be read/);
    }
  }
});

test('a managed computer, a missing app and a missing port are refused', async () => {
  const managed = world();
  writeFileSync(managed.managed, '');
  assert.equal((await managed.app.status()).managed, true);
  await assert.rejects(managed.app.connect(), /Your organization manages/);
  const hybrid = world({ files: { [META]: { hybridPointer: {} } } });
  await assert.rejects(hybrid.app.connect(), /Your organization manages/);
  const missing = world({ used: false });
  assert.equal((await missing.app.status()).installed, false);
  await assert.rejects(missing.app.connect(), /was not found/);
  const portless = world({ port: null });
  await assert.rejects(portless.app.connect(), /No proxy port/);
  assert.deepEqual([managed.all(), missing.all(), portless.all()], [{}, {}, {}]);
});

test('two at once go one after the other, and a failure does not hold up the next', async () => {
  const w = world({ files: OWN });
  await Promise.all([w.app.connect(), w.app.connect(), w.app.disconnect(), w.app.connect(), w.app.disconnect()]);
  assert.deepEqual(parsed(w), OWN);
  writeFileSync(join(w.dir, APP), '{ broken');
  const failed = w.app.connect();
  writeFileSync(join(w.data, 'other'), '');
  await assert.rejects(failed);
  writeFileSync(join(w.dir, APP), '{}');
  await w.app.connect();
  assert.equal(await stateOf(w), 'connected');
});

test('disconnecting without having connected changes nothing', async () => {
  const w = world({ files: OWN });
  await w.app.disconnect();
  assert.deepEqual(parsed(w), OWN);
});

test('what the user chose in the app since connecting is what comes back', async () => {
  const w = world();
  await w.app.connect();
  const ours = w.read(META), theirs = { ...ours, appliedId: THEIRS, entries: [...ours.entries, { id: THEIRS, name: 'Mine' }] };
  writeFileSync(join(w.dir, META), JSON.stringify(theirs));
  writeFileSync(join(w.dir, 'configLibrary', `${THEIRS}.json`), JSON.stringify(OWN[join('configLibrary', `${THEIRS}.json`)]));
  assert.equal(await stateOf(w), 'other');
  await w.app.connect();
  await w.app.disconnect();
  assert.deepEqual([w.read(META).appliedId, w.read(APP).deploymentMode, await stateOf(w)], [THEIRS, '3p', 'other']);
  assert.equal(existsSync(join(w.dir, DEV)), false, 'Developer Mode was ours all along');
  writeFileSync(join(w.dir, APP), '{"deploymentMode":"1p"}');
  await w.app.connect();
  await w.app.disconnect();
  assert.deepEqual(w.read(APP), { deploymentMode: '1p' });
});

const noLinks = process.platform === 'win32' ? 'needs symbolic links' : false;

test('a settings file behind a link: the file it points to is changed and the link stays', { skip: noLinks }, async () => {
  const w = world({ files: OWN }), real = join(w.data, '..', 'mine.json');
  renameSync(join(w.dir, APP), real);
  symlinkSync(real, join(w.dir, APP));
  await w.app.connect();
  assert.equal(JSON.parse(readFileSync(real, 'utf8')).deploymentMode, '3p');
  await w.app.disconnect();
  assert.equal(lstatSync(join(w.dir, APP)).isSymbolicLink(), true);
  assert.deepEqual(JSON.parse(readFileSync(real, 'utf8')), OWN[APP]);
  writeFileSync(real, '{}');
  await w.app.connect();
  await w.app.disconnect();
  assert.deepEqual([lstatSync(join(w.dir, APP)).isSymbolicLink(), readFileSync(real, 'utf8')], [true, '{}\n']);
});

test('our entry taken out in the app: the mode we set does not count as the user\'s', async () => {
  const w = world();
  await w.app.connect();
  writeFileSync(join(w.dir, META), '{"appliedId":"","entries":[]}');
  await w.app.connect();
  await w.app.disconnect();
  assert.equal(existsSync(join(w.dir, APP)), false);
});
