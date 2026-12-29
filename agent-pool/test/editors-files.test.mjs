// Settings files that are broken or cannot be written.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { chmodSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { editor, ENV_KEY } from './support/editor-home.mjs';

const BROKEN = ['{', '[]', '"text"', '{ "a": 1', '{ "a" 1 }', '{ "a": 1 "b": 2 }', '{ a: 1 }', '{ "a": "open }',
  '{ /* open', '{ "a": { "b": 1 }', '{ "a": 1,, }', `{ "${ENV_KEY}": [ { "name": } ] }`,
  // These get past the reading of the top level and are caught before the write.
  '{ "a": { b } }', '{ "a": tru }', '{} and more'];

test('a broken file is never written over, by connecting or disconnecting', async () => {
  for (const text of BROKEN) {
    const { ide, id, read, backups, state } = editor(text);
    await assert.rejects(ide.connect(id), Error, text);
    // One that reads as not connected is left alone without an error.
    await ide.disconnect(id).catch(() => {});
    assert.deepEqual([read(), backups(), state()], [text, [], null], text);
  }
});

const skip = process.platform === 'win32' || process.getuid?.() === 0 ? 'needs file permissions' : false;

test('in a folder that cannot be written the file stays and nothing is remembered', { skip }, async t => {
  const { ide, id, file, read, backups, state } = editor('{}');
  chmodSync(dirname(file), 0o555);
  t.after(() => chmodSync(dirname(file), 0o755));
  await assert.rejects(ide.connect(id), { code: 'EACCES' });
  assert.deepEqual([read(), state()], ['{}', null]);
  assert.equal(backups().length, 1, 'the copy was made before the failure');
});

test('a file that cannot be read is not written over', { skip }, async t => {
  const { ide, id, file } = editor('{}');
  chmodSync(file, 0o000);
  t.after(() => chmodSync(file, 0o644));
  await assert.rejects(ide.connect(id), { code: 'EACCES' });
  const listed = (await ide.list()).ides.find(i => i.id === id);
  assert.match(listed.error, /^settings\.json could not be read: EACCES/);
  assert.deepEqual([listed.state, listed.current], ['none', '\u2014']);
});

test('when no copy can be made, the settings are left alone', async () => {
  const { ide, id, data, read, state } = editor('{}');
  writeFileSync(join(data, 'ide-backups'), 'a file where the folder should be');
  await assert.rejects(ide.connect(id), { code: 'EEXIST' });
  assert.deepEqual([read(), state()], ['{}', null]);
});

test('a damaged record of what was there counts as none', async () => {
  const { ide, id, stateFile, read, state } = editor('{}');
  await ide.connect(id);
  writeFileSync(stateFile, '{ damaged');
  await ide.disconnect(id);
  assert.deepEqual([read().includes('ANTHROPIC_BASE_URL'), state()], [false, {}]);
});
