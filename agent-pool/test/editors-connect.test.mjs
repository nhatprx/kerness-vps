// Connecting and disconnecting an editor: what is written, what is kept for later, and what comes back.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync, writeFileSync } from 'node:fs';
import { editor, entry, ENV_KEY, POOL, PORT, variables } from './support/editor-home.mjs';

const settings = list => `{
  // The user's own notes stay.
  "editor.fontSize": 14, /* also this */
  "${ENV_KEY}": ${JSON.stringify(list)},
  "files.exclude": { "**/out": true, },
}
`;
const MINE = entry('MY_OWN', 'keep me');
const PROXY = entry('HTTPS_PROXY', 'http://localhost:3456');
const CA = entry('NODE_EXTRA_CA_CERTS', '/made/up/ca.pem');
const around = text => text.replace(/"claudeCode\.environmentVariables": \[[\s\S]*?\](?=,\n)/, 'X');

test('connecting replaces the variables that steer traffic and keeps the rest of the file', async () => {
  const before = settings([MINE, PROXY, CA]);
  const { ide, id, read, file, backups } = editor(before);
  const done = await ide.connect(id);
  assert.equal(done.ok, true);
  assert.deepEqual(variables(read()), [MINE, POOL]);
  assert.equal(around(read()), around(before));
  assert.equal(backups().length, 1);
  assert.equal(readFileSync(backups()[0], 'utf8'), before);
  assert.deepEqual(done.log, [
    'Claude Code extension already installed (2.0.1).',
    `Wrote ${ENV_KEY} in ${file}: ANTHROPIC_BASE_URL=http://localhost:${PORT}`,
    `Backup of the previous file: ${backups()[0]}`,
  ]);
});

test('disconnecting puts the replaced variables back, after the user\'s own', async () => {
  const { ide, id, read, state, backups, file } = editor(settings([PROXY, MINE, CA]));
  await ide.connect(id);
  assert.deepEqual([state().vscode.previous, state().vscode.keyExisted], [[PROXY, CA], true]);
  const connected = read();
  const done = await ide.disconnect(id);
  assert.deepEqual(variables(read()), [MINE, PROXY, CA], 'the order is not the old one');
  assert.deepEqual(state(), {});
  assert.equal(readFileSync(backups()[1], 'utf8'), connected);
  assert.equal(done.log[0], `Restored the previous settings in ${file}: HTTPS_PROXY, NODE_EXTRA_CA_CERTS`);
});

test('a second connect changes nothing and keeps what was there first', async () => {
  const { ide, id, read, state, backups } = editor(settings([PROXY]));
  await ide.connect(id);
  const once = read(), first = state();
  await ide.connect(id);
  assert.equal(read(), once);
  assert.deepEqual(state(), first);
  assert.equal(backups().length, 2, 'a backup before every write');
  await ide.disconnect(id);
  assert.deepEqual(variables(read()), [PROXY]);
});

test('a variable changed while connected is lost: the first snapshot wins', async () => {
  const { ide, id, read, file } = editor(settings([PROXY]));
  await ide.connect(id);
  writeFileSync(file, settings([entry('NO_PROXY', 'later.example.com')]));
  await ide.connect(id);
  await ide.disconnect(id);
  assert.deepEqual(variables(read()), [PROXY]);
});

test('a key that was not there is gone again, and an empty one stays empty', async () => {
  const none = editor('{\n  "a": 1\n}\n');
  await none.ide.connect('vscode');
  await none.ide.disconnect('vscode');
  assert.equal(none.read(), '{\n  "a": 1\n}\n');
  const empty = editor(settings([]));
  await empty.ide.connect('vscode');
  await empty.ide.disconnect('vscode');
  assert.deepEqual(variables(empty.read()), []);
});

test('no file and an empty file are both connected; only a file with something in it is backed up', async () => {
  for (const text of [null, '', '  \n']) {
    const { ide, id, read, backups, state } = editor(text);
    const done = await ide.connect(id);
    assert.deepEqual(variables(read()), [POOL]);
    const copies = text ? 1 : 0;   // a file of blanks counts as something
    assert.equal(backups().length, copies);
    assert.equal(done.log.length, 2 + copies);
    assert.deepEqual([state().vscode.previous, state().vscode.keyExisted], [null, false]);
    await ide.disconnect(id);
    assert.match(read(), /^\{\s*\}\n$/, 'the file is left behind, empty');
  }
});

test('an unknown editor, or no port, is refused before anything is touched', async () => {
  const { ide, read } = editor('{}');
  await assert.rejects(ide.connect('emacs'), { message: 'Unknown IDE: emacs' });
  await assert.rejects(ide.disconnect('__proto__'), { message: 'Unknown IDE: __proto__' });
  const portless = editor('{}', { port: null });
  await assert.rejects(portless.ide.connect('vscode'), { message: 'No proxy port in the config.' });
  assert.deepEqual([read(), portless.read(), portless.state()], ['{}', '{}', null]);
});
