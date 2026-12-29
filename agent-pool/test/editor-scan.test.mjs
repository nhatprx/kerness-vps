// Finding the editors on a computer by what they say about themselves. All of them are made up: nothing here is run.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readdirSync, rmSync, symlinkSync, writeFileSync } from 'node:fs';
import { delimiter, join, sep } from 'node:path';
import { allEditors, isRunning, userDir } from '../src/server/editors.mjs';
import { addExtension, editor, POOL, variables } from './support/editor-home.mjs';
import { placeEditor, PRODUCTS } from './support/made-up-editor.mjs';
import { ownHome } from './support/own-home.mjs';

const MAC = process.platform === 'darwin', WIN = process.platform === 'win32';
const found = async () => (await allEditors()).filter(ide => ide.program);
const listed = async ide => (await ide.list()).ides;

test('a known editor has the name people use, and everything else from its own file', async () => {
  const { programs } = ownHome(), at = placeEditor(programs, PRODUCTS.vscode, { cli: '' });
  assert.deepEqual(await found(), [{
    id: 'vscode', name: 'VS Code', bin: 'code', dir: 'Code', ext: '.vscode/extensions',
    cli: at.cli, program: at.program + sep, root: at.root,
  }]);
});

test('an editor nobody has heard of is found, whatever its folder is called', async () => {
  const { programs } = ownHome();
  placeEditor(programs, PRODUCTS.nova, { folder: 'My editor' });
  const [nova] = await found();
  assert.deepEqual([nova.id, nova.name, nova.dir, nova.ext], ['nova-edit', 'Nova Editor', 'Nova Edit', '.nova-edit/extensions']);
  assert.match(userDir(nova), /Nova Edit[\\/]User$/);
});

test('two copies are one editor, and one in a subfolder counts on a Mac', async () => {
  const { programs } = ownHome();
  placeEditor(programs, PRODUCTS.cursor, { folder: 'Cursor' });
  placeEditor(programs, PRODUCTS.cursor, { folder: 'Cursor 2' });
  placeEditor(join(programs, 'Tools'), PRODUCTS.kiro);
  assert.deepEqual((await found()).map(ide => ide.id), MAC ? ['cursor', 'kiro'] : ['cursor']);
});

test('a name that would clash with a known editor gets an id of its own, as does one without Latin letters', async () => {
  const { programs } = ownHome();
  placeEditor(programs, { ...PRODUCTS.nova, nameShort: 'VSCode', nameLong: 'One' });
  placeEditor(programs, { ...PRODUCTS.nova, nameShort: '\u7f16\u8f91\u5668', nameLong: 'Two' });
  const ids = (await found()).map(ide => ide.id);
  assert.equal(ids[0], 'other-vscode');
  assert.match(ids[1], /^[0-9a-f]{12}$/);
});

const REFUSED = [
  ['no names', {}], ['broken', '{ "nameShort": '], ['empty', ''], ['a list', '[]'], ['null', 'null'],
  ['a program that is no editor', { nameShort: 'Player', version: '1' }],
  ['a folder outside', { ...PRODUCTS.nova, nameShort: '../../Code' }],
  ['a folder above', { ...PRODUCTS.nova, dataFolderName: '..' }],
  ['a program elsewhere', { ...PRODUCTS.nova, applicationName: '/bin/sh' }],
  ['a Windows path', { ...PRODUCTS.nova, applicationName: 'a\\b' }],
  ['a name that is no text', { ...PRODUCTS.nova, dataFolderName: 5 }],
];
test('what is not an editor, or names a path, is left out, and does not hide the others', async () => {
  for (const [what, product] of REFUSED) {
    const { programs } = ownHome();
    placeEditor(programs, product, { folder: 'Another' });
    placeEditor(programs, PRODUCTS.kiro);
    assert.deepEqual((await found()).map(ide => ide.id), ['kiro'], what);
  }
});

test('nothing there, and no such folder, is no fault', async () => {
  const { programs } = ownHome();
  assert.deepEqual(await found(), []);
  rmSync(programs, { recursive: true });
  assert.deepEqual(await found(), []);
});

test('the command line on the PATH is used when the program brings none', { skip: WIN }, async () => {
  const { programs, bin } = ownHome();
  placeEditor(programs, PRODUCTS.trae);
  assert.equal((await found())[0].cli, null);
  writeFileSync(join(bin, 'trae'), '', { mode: 0o755 });
  assert.equal((await found())[0].cli, join(bin, 'trae'));
});

test('on Linux a program elsewhere is found through its link on the PATH', { skip: MAC || WIN }, async () => {
  const { home, bin } = ownHome(), at = placeEditor(join(home, 'elsewhere'), PRODUCTS.vscode, { cli: '' });
  symlinkSync(at.cli, join(bin, 'code'));
  assert.deepEqual((await found()).map(ide => [ide.id, ide.root]), [['vscode', at.root]]);
});

test('on Windows the folder named by version is looked into, also from the PATH', { skip: !WIN }, async () => {
  const { home, programs } = ownHome();
  placeEditor(programs, PRODUCTS.vscode, { version: '0a1b2c3d4e', cli: '' });
  const away = placeEditor(join(home, 'elsewhere'), PRODUCTS.kiro, { version: '0a1b2c3d4e', cli: '' });
  process.env.PATH = [join(away.program, 'bin'), process.env.PATH].join(delimiter);
  assert.deepEqual((await found()).map(ide => ide.id), ['vscode', 'kiro']);
});

test('it runs when a process was started from its folder', async () => {
  const { programs } = ownHome(), at = placeEditor(programs, PRODUCTS.cursor), [ide] = await found();
  const all = line => new Map([[1, { parent: 0, line }]]);
  assert.equal(isRunning(ide, all(join(at.program, 'x', 'Cursor'))), true);
  assert.equal(isRunning(ide, all(`${at.program}2${sep}Cursor`)), false);
  assert.equal(isRunning(ide, null), false);
  assert.equal(isRunning({ program: null }, all('')), false);
});

test('an unknown editor is connected and taken off again, also by another run of the app', async () => {
  const before = '{\n  // mine\n  "a": 1\n}\n', world = editor(before, { id: 'nova-edit' });
  const { log } = await world.ide.connect('nova-edit');
  assert.equal(log[0], 'Claude Code extension already installed (2.0.1).');
  assert.deepEqual(variables(world.read()), [POOL]);
  assert.deepEqual((await listed(world.ide)).map(i => [i.id, i.name, i.state]), [['nova-edit', 'Nova Editor', 'connected']]);
  await world.ide.disconnect('nova-edit');
  assert.equal(world.read(), before);
});

test('an unknown editor that is gone while it was connected can still be disconnected', async () => {
  const world = editor('{}', { id: 'nova-edit' });
  await world.ide.connect('nova-edit');
  for (const name of readdirSync(world.programs)) rmSync(join(world.programs, name), { recursive: true });
  const rows = (await listed(world.ide)).map(i => [i.id, i.name, i.state, i.running]);
  assert.deepEqual(rows, [['nova-edit', 'Nova Editor', 'connected', false]]);
  await world.ide.disconnect('nova-edit');
  assert.deepEqual([variables(world.read()), world.state()], [undefined, {}]);
  assert.deepEqual(await listed(world.ide), []);
});

test('two unknown editors with the same id: Disconnect only touches the one that was connected', async () => {
  const world = editor('{}', { id: 'nova-edit' });
  await world.ide.connect('nova-edit');
  for (const name of readdirSync(world.programs)) rmSync(join(world.programs, name), { recursive: true });
  placeEditor(world.programs, { ...PRODUCTS.nova, nameShort: 'nova-edit', nameLong: 'Another' });
  assert.deepEqual((await listed(world.ide)).map(i => [i.name, i.state]), [['Nova Editor', 'connected']]);
  await world.ide.disconnect('nova-edit');
  assert.equal(variables(world.read()), undefined);
});

test('two editors connected at the same moment are both kept', async () => {
  const world = editor('{}');
  placeEditor(world.programs, PRODUCTS.cursor);
  addExtension(world.home, 'cursor');
  await Promise.all(['vscode', 'cursor', 'nope'].map(id => world.ide.connect(id).catch(e => assert.match(e.message, /Unknown IDE/))));
  assert.deepEqual(Object.keys(world.state()), ['vscode', 'cursor']);
});

test('a program of the same name that is another one is never taken for the command line', { skip: WIN }, async () => {
  const { programs, bin } = ownHome();
  placeEditor(programs, { ...PRODUCTS.nova, applicationName: 'git' });
  writeFileSync(join(bin, 'git'), '', { mode: 0o755 });
  assert.equal((await found())[0].cli, null);
});

test('settings an editor left behind: on a Mac only one that is connected is still listed', async () => {
  const world = editor('{}', { here: false }), rest = MAC ? [] : ['vscode'];
  addExtension(world.home, 'vscode');
  assert.deepEqual((await listed(world.ide)).map(i => i.id), rest);
  await world.ide.connect('vscode');
  assert.deepEqual((await listed(world.ide)).map(i => i.id), ['vscode']);
  await world.ide.disconnect('vscode');
  assert.deepEqual((await listed(world.ide)).map(i => i.id), rest);
});

test('whether open windows are stale: only after a change, and where the extension was there before', async () => {
  const world = editor('{}'), first = await world.ide.connect('vscode'), second = await world.ide.connect('vscode');
  assert.deepEqual([first.stale, first.extension, second.stale], [true, true, false]);
  assert.equal((await world.ide.disconnect('vscode')).stale, true);
  assert.equal((await world.ide.disconnect('vscode')).stale, false);
  const fresh = editor('{}', { extension: false }), done = await fresh.ide.connect('vscode');
  assert.deepEqual([done.stale, done.extension], [false, false]);
});
