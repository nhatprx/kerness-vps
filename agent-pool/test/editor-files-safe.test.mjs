// The files connecting an editor reads and writes: links, read-only files, modes, editors never connected, and one
// broken editor among several.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { chmodSync, existsSync, lstatSync, mkdirSync, readFileSync, renameSync, statSync, symlinkSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { editor, entry, ENV_KEY, POOL, variables } from './support/editor-home.mjs';

const noLinks = process.platform === 'win32' ? 'needs symbolic links' : false;
const noModes = process.platform === 'win32' ? 'needs file permissions' : false;
const rootOrWindows = noModes || (process.getuid?.() === 0 ? 'root can write anything' : false);
const WRAPPER = 'claudeCode.claudeProcessWrapper';
const PROXY = entry('HTTPS_PROXY', 'http://name:made-up-password@proxy.example.com');
const withVariables = list => JSON.stringify({ [ENV_KEY]: list });
const mode = path => statSync(path).mode & 0o777;
const wrapperOf = path => JSON.parse(readFileSync(path, 'utf8'))[WRAPPER];

// What wrap writes to the server's log.
function logOf(t) {
  const said = t.mock.method(console, 'error', () => {});
  return () => said.mock.calls.map(c => c.arguments.join(' '));
}

function linked(world) {
  const real = join(world.home, 'dotfiles', 'settings.json');
  mkdirSync(dirname(real));
  renameSync(world.file, real);
  symlinkSync(real, world.file);
  return real;
}

function second(world, text) {
  const file = world.fileOf('cursor');
  mkdirSync(dirname(file), { recursive: true });
  writeFileSync(file, text);
  return file;
}

test('settings behind a link: the file it points to is changed and the link stays', { skip: noLinks }, async () => {
  const world = editor(withVariables([PROXY]));
  const real = linked(world);
  await world.ide.connect('vscode');
  assert.equal(lstatSync(world.file).isSymbolicLink(), true);
  assert.deepEqual(variables(readFileSync(real, 'utf8')), [POOL]);
  await world.ide.wrap('/p', '/p');
  assert.equal(wrapperOf(real), '/p');
  await world.ide.disconnect('vscode');
  assert.equal(lstatSync(world.file).isSymbolicLink(), true);
  assert.deepEqual(variables(readFileSync(real, 'utf8')), [PROXY]);
});

test('a link that points nowhere is refused and nothing changes', { skip: noLinks }, async () => {
  const world = editor(null);
  const gone = join(world.home, 'gone', 'settings.json');
  symlinkSync(gone, world.file);
  await assert.rejects(world.ide.connect('vscode'), {
    message: 'VS Code: settings.json is a link that points to no file. Repair or remove the link, then try again.',
  });
  assert.equal(lstatSync(world.file).isSymbolicLink(), true);
  assert.deepEqual([existsSync(gone), world.state(), world.backups()], [false, null, []]);
});

const READ_ONLY = { message: 'VS Code: settings.json is read-only. Make it writable, then try again.' };

test('a read-only file is refused and nothing changes', { skip: rootOrWindows }, async () => {
  const world = editor('{}');
  chmodSync(world.file, 0o444);
  await assert.rejects(world.ide.connect('vscode'), READ_ONLY);
  assert.deepEqual([world.read(), mode(world.file), world.state(), world.backups()], ['{}', 0o444, null, []]);
});

test('a file made read-only while connected is not disconnected or wrapped', { skip: rootOrWindows }, async t => {
  const log = logOf(t);
  const world = editor('{}');
  await world.ide.connect('vscode');
  const connected = world.read(), record = world.state();
  chmodSync(world.file, 0o444);
  await assert.rejects(world.ide.disconnect('vscode'), READ_ONLY);
  assert.deepEqual(await world.ide.wrap('/p', '/p'), []);
  assert.deepEqual(log(), [READ_ONLY.message]);
  assert.deepEqual([world.read(), world.state(), world.backups().length], [connected, record, 1]);
});

test('copies and the record are for the user alone; the settings keep their mode', { skip: noModes }, async t => {
  const world = editor(withVariables([PROXY]));
  chmodSync(world.file, 0o664);
  const mask = process.umask(0o022);
  t.after(() => process.umask(mask));
  await world.ide.connect('vscode');
  assert.deepEqual([mode(world.file), mode(world.backups()[0]), mode(world.stateFile)], [0o664, 0o600, 0o600]);
  // As an earlier version left them: closed when next written.
  chmodSync(world.backups()[0], 0o644);
  chmodSync(world.stateFile, 0o644);
  await world.ide.connect('vscode');
  assert.deepEqual([...world.backups().map(mode), mode(world.stateFile)], [0o600, 0o600, 0o600]);
});

test('disconnecting an editor that was never connected changes nothing', async () => {
  const text = withVariables([PROXY]);
  const world = editor(text);
  const { ok, log, stale } = await world.ide.disconnect('vscode');
  assert.deepEqual([ok, log, stale], [true, ['VS Code was not connected by Agent Pool: nothing was changed.'], false]);
  assert.deepEqual([world.read(), world.backups(), world.state()], [text, [], null]);
});

test('and it creates no file or folder', async () => {
  const world = editor(null);
  await world.ide.disconnect('vscode');
  await world.ide.disconnect('cursor');
  assert.deepEqual([existsSync(world.file), existsSync(dirname(world.fileOf('cursor'))), world.state()], [false, false, null]);
});

test('without a record, or with a damaged one, only an editor that points at this pool is taken off it', async () => {
  for (const record of [null, '{ damaged', 'null', '{"cursor":{}}']) {
    const other = withVariables([PROXY]);
    const away = editor(other);
    if (record) writeFileSync(away.stateFile, record);
    await away.ide.disconnect('vscode');
    assert.deepEqual([away.read(), away.backups()], [other, []], record);
    const here = editor(withVariables([entry('NO_PROXY', 'example.com'), POOL]));
    if (record) writeFileSync(here.stateFile, record);
    await here.ide.disconnect('vscode');
    assert.deepEqual(variables(here.read()), [entry('NO_PROXY', 'example.com')], record);
  }
});

test('a broken file does not stop the wrapper for the editors after it, and is logged', async t => {
  const log = logOf(t);
  const broken = `{ "${ENV_KEY}": ${JSON.stringify([POOL])}, "a": { b } }`;
  const world = editor(broken);
  const after = second(world, withVariables([POOL]));
  assert.deepEqual(await world.ide.wrap('/p', '/p'), []);
  assert.deepEqual(log(), ['VS Code: settings.json is not valid, so it was not changed.']);
  assert.equal(world.read(), broken);
  assert.equal(wrapperOf(after), '/p');
});

test('a read-only or unwritable editor is logged without its path, and the next one gets the wrapper', { skip: rootOrWindows }, async t => {
  const log = logOf(t);
  for (const [lock, why] of [
    [world => chmodSync(world.file, 0o444), READ_ONLY.message],
    [world => chmodSync(dirname(world.file), 0o555), 'VS Code: settings.json could not be changed (EACCES).'],
  ]) {
    const world = editor(withVariables([POOL]));
    const after = second(world, withVariables([POOL]));
    const before = log().length;
    lock(world);
    t.after(() => chmodSync(dirname(world.file), 0o755));
    assert.deepEqual(await world.ide.wrap('/p', '/p'), []);
    assert.deepEqual(log().slice(before), [why]);
    assert.equal(wrapperOf(after), '/p');
  }
});

test('trying again and again to change an editor that refuses leaves no copies behind', { skip: rootOrWindows }, async t => {
  logOf(t);
  const world = editor('{}'), folder = dirname(world.file);
  await world.ide.connect('vscode');
  const before = world.backups();
  chmodSync(folder, 0o555);
  t.after(() => chmodSync(folder, 0o755));
  for (let i = 0; i < 3; i++) await world.ide.wrap('/p', '/p');
  assert.deepEqual(world.backups(), before);
  chmodSync(folder, 0o755);
  await world.ide.wrap('/p', '/p');
  assert.deepEqual([wrapperOf(world.file), world.backups().length], ['/p', before.length + 1]);
});

test('a broken file matters for an editor that was connected, and for no other', async t => {
  logOf(t);
  const world = editor('{}'), broken = second(world, '{ "a": 1 "b": 2 }'), why = [];
  await world.ide.connect('vscode');
  await world.ide.wrap('/p', '/p', said => why.push(said));
  assert.deepEqual([why, wrapperOf(world.file)], [[], '/p']);
  writeFileSync(world.file, readFileSync(broken));
  await world.ide.wrap('/p', '/p', said => why.push(said));
  assert.deepEqual(why, ['VS Code: settings.json is not valid, so it was not changed.']);
});

test('a variables setting that is not a list is refused without the folder of the file', async () => {
  const world = editor(JSON.stringify({ [ENV_KEY]: 5 }));
  const message = `VS Code: "${ENV_KEY}" in settings.json is not a list. `
    + 'Change it to a list ([ ]) or delete that setting, then try again.';
  await assert.rejects(world.ide.connect('vscode'), { message });
  await assert.rejects(world.ide.disconnect('vscode'), { message });
});

test('copies made in the same millisecond are all kept, in order', async t => {
  t.mock.timers.enable({ apis: ['Date'], now: Date.UTC(2030, 0, 1) });
  const world = editor('{}'), seen = [];
  for (let i = 0; i < 3; i++) {
    seen.push(world.read());
    await world.ide.connect('vscode');
    writeFileSync(world.file, `{ "n": ${i} }`);
  }
  assert.deepEqual(world.backups().map(path => readFileSync(path, 'utf8')), seen);
});
