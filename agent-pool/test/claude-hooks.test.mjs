// Our hooks in a settings.json that begins with a byte order mark, as Windows PowerShell 5 writes it.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { existsSync, readdirSync, readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { hookEntry, setHooks } from '../src/server/claude-hooks.mjs';
import { throwawayFolder } from './support/cleanup.mjs';

const BOM = '\uFEFF';
const USER = { model: 'example', hooks: { Stop: [{ hooks: [{ type: 'command', command: 'echo mine' }] }] } };
const ENTRY = hookEntry(1234, 'test');

/** A settings folder of its own with this text in settings.json. The real one is never touched. */
function settings(text) {
  const dir = throwawayFolder(), file = join(dir, 'settings.json');
  process.env.CLAUDE_CONFIG_DIR = dir;
  writeFileSync(file, text);
  return { file, backups: join(dir, 'backups'), read: () => JSON.parse(readFileSync(file, 'utf8')) };
}

test('hooks go into and out of a file with a BOM, and the other settings stay', async () => {
  const before = BOM + JSON.stringify(USER);
  const w = settings(before);
  await setHooks({ PermissionRequest: ENTRY }, w.backups);
  assert.deepEqual(w.read(), { ...USER, hooks: { ...USER.hooks, PermissionRequest: [ENTRY] } });
  const [copy] = readdirSync(w.backups);
  assert.equal(readFileSync(join(w.backups, copy), 'utf8'), before, 'the copy is the file as it was');

  writeFileSync(w.file, BOM + readFileSync(w.file, 'utf8'));
  await setHooks({ PermissionRequest: null });
  assert.deepEqual(w.read(), USER);
});

test('invalid JSON after a BOM, or a second BOM, is refused and the file left as it was', async () => {
  for (const text of [`${BOM}{ "model": `, `${BOM}${BOM}{}`]) {
    const w = settings(text);
    await assert.rejects(setHooks({ PermissionRequest: ENTRY }, w.backups), /is not valid JSON, so it was left alone/);
    assert.equal(readFileSync(w.file, 'utf8'), text);
    assert(!existsSync(w.backups));
  }
});
