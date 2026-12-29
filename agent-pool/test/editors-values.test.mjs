// What a settings file holds and how much of it survives connecting: the user's values, odd shapes and formats.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { editor, entry, ENV_KEY, POOL, variables } from './support/editor-home.mjs';

const around = value => `{\n  "${ENV_KEY}": ${value}\n}\n`;

test('commas and comments around the variables are read', async () => {
  const { ide, id, read } = editor(around('[\n    // mine\n    { "name": "A", "value": "1", }, /* and */\n  ],'));
  await ide.connect(id);
  assert.deepEqual(variables(read()), [entry('A', '1'), POOL]);
});

test('strings elsewhere that look like comments or commas are not touched', async () => {
  const other = '"a // b": "/* not a comment */ ,} ,]",\n  "path": "C:\\\\x \\" }"';
  const { ide, id, read } = editor(`{\n  ${other}\n}\n`);
  await ide.connect(id);
  assert(read().includes(other));
});

test('a byte order mark and Windows line ends stay', async () => {
  const marked = editor('\uFEFF{\r\n  "a": 1\r\n}\r\n');
  await marked.ide.connect('vscode');
  assert(marked.read().startsWith('\uFEFF{\r\n  "a": 1'));
  assert.doesNotMatch(marked.read(), /[^\r]\n/);
  assert.deepEqual(variables(marked.read()), [POOL]);
});

test('a last member with a comment keeps the comment on its line', async () => {
  const { ide, id, read } = editor('{\n  "a": 1 // one\n}\n');
  await ide.connect(id);
  assert.match(read(), /"a": 1, \/\/ one\n/);
  await ide.disconnect(id);
  assert.match(read(), /^\{\n  "a": 1 \/\/ one\n\}\n$/);
});
