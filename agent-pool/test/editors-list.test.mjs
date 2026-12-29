// The list of editors shown in the app, the installing of the extension, and the program the editor starts Claude
// Code through.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { EXTENSION_ID, SUPPORTED } from '../src/server/ide.mjs';
import { addExtension, editor, entry, ENV_KEY, POOL, PORT, variables } from './support/editor-home.mjs';

const WRAPPER = 'claudeCode.claudeProcessWrapper';
const one = async (ide, id) => (await ide.list()).ides.find(i => i.id === id);
const withVariables = list => JSON.stringify({ [ENV_KEY]: list });

test('the names that are offered', () => {
  assert.equal(EXTENSION_ID, 'anthropic.claude-code');
  assert.deepEqual(SUPPORTED,
    ['VS Code', 'VS Code Insiders', 'Cursor', 'Windsurf', 'VSCodium', 'Antigravity', 'Kiro', 'Trae']);
});

const STATES = [
  [[POOL], 'connected', `Agent Pool \u00b7 :${PORT}`],
  [[entry('ANTHROPIC_BASE_URL', `http://[::1]:${PORT}`)], 'connected', `Agent Pool \u00b7 :${PORT}`],
  [[POOL, entry('HTTPS_PROXY', 'http://127.0.0.1:3456')], 'other', 'Proxy :3456 (main proxy)'],
  [[entry('https_proxy', 'http://proxy.example.com:8')], 'other', 'Proxy http://proxy.example.com:8'],
  [[entry('ANTHROPIC_BASE_URL', 'http://localhost:1')], 'other', 'Base URL http://localhost:1'],
  [[entry('ANTHROPIC_BASE_URL', `http://pool.example.com:${PORT}`)], 'other', `Base URL http://pool.example.com:${PORT}`],
  [[entry('HTTP_PROXY', 'http://proxy.example.com')], 'none', 'Direct (no proxy)'],
  [[], 'none', 'Direct (no proxy)'],
];

test('the state says where the editor sends its traffic', async () => {
  for (const [list, state, current] of STATES) {
    const { ide, id } = editor(withVariables(list));
    const listed = await one(ide, id);
    assert.deepEqual([listed.state, listed.current], [state, current], JSON.stringify(list));
  }
});

test('an editor is listed with its extension, file and whether it can be restored', async () => {
  const { ide, id, file, home } = editor('{}');
  addExtension(home, id, '2.0.10-darwin-arm64');
  const listed = await one(ide, id);
  assert.deepEqual([listed.name, listed.settingsPath, listed.restorable, listed.error], ['VS Code', file, false, null]);
  assert.equal(listed.extension, '2.0.10', 'the last by name');
  await ide.connect(id);
  assert.equal((await one(ide, id)).restorable, true);
  const all = await ide.list();
  assert.deepEqual([all.port, all.supported], [PORT, SUPPORTED]);
  assert.deepEqual(all.ides.map(i => i.id), [id], 'what is not on this computer is not listed');
});

test('a broken file is named in the list', async () => {
  const { ide, id } = editor('{ broken');
  assert.match((await one(ide, id)).error, /^settings\.json could not be read: /);
});

// Its program is a made-up one on PATH.
const trae = process.platform === 'win32' && 'a script stands in for the program';
const program = (bin, script) => writeFileSync(join(bin, 'trae'), `#!/bin/sh\n${script}\n`, { mode: 0o755 });

test('a missing extension is installed with the editor\'s own program', { skip: trae }, async () => {
  const { ide, id, bin, home } = editor('{}', { id: 'trae', extension: false });
  program(bin, `echo "$@" > "${home}/called"; echo installed`);
  const { log } = await ide.connect(id);
  assert.deepEqual(log.slice(0, 2), [`$ trae --install-extension ${EXTENSION_ID}`, 'installed']);
  assert.equal(readFileSync(join(home, 'called'), 'utf8').trim(), `--install-extension ${EXTENSION_ID}`);
});

test('when it cannot be installed the editor is connected all the same', { skip: trae }, async () => {
  const failing = editor('{}', { id: 'trae', extension: false });
  program(failing.bin, 'echo no network >&2; exit 1');
  const failed = await failing.ide.connect('trae');
  assert.match(failed.log[2], /^Could not install the extension automatically/);
  assert.equal(failed.ok, true);
  const without = editor('{}', { id: 'trae', extension: false });
  const { log } = await without.ide.connect('trae');
  assert.match(log[0], /is not installed and the Trae command line was not found/);
  assert.deepEqual(variables(without.read()), [POOL]);
});

test('the wrapper is set only where the editor is connected, and taken away when it is not', async () => {
  const world = editor(withVariables([POOL]));
  const other = world.fileOf('cursor');
  mkdirSync(dirname(other), { recursive: true });
  writeFileSync(other, withVariables([]));
  assert.deepEqual(await world.ide.wrap('/p', '/p'), []);
  assert.equal(JSON.parse(world.read())[WRAPPER], '/p');
  assert.equal(readFileSync(other, 'utf8'), withVariables([]));
  assert.equal(world.backups().length, 1);
  await world.ide.wrap('/p', '/p');
  assert.equal(world.backups().length, 1, 'nothing to do, nothing written');
  await world.ide.disconnect('vscode');
  await world.ide.wrap('/p', '/p');
  assert.equal(JSON.parse(world.read())[WRAPPER], undefined);
});

test('the wrapper leaves missing, empty and unreadable files alone', async () => {
  for (const text of [null, '', '{ broken']) {
    const { ide, file, read, backups } = editor(text);
    assert.deepEqual(await ide.wrap('/p', '/p'), []);
    assert.equal(existsSync(file) ? read() : null, text);
    assert.deepEqual(backups(), []);
  }
});
