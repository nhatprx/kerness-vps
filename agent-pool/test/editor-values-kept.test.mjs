// Connecting an editor changes nothing in its settings.json that is not Agent Pool's: the values, the fields and
// order of the user's variables, a setting that is not a list, and the line endings.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { existsSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { allEditors } from '../src/server/editors.mjs';
import { parseValue } from '../src/server/jsonc.mjs';
import { editor, entry, ENV_KEY, POOL, variables } from './support/editor-home.mjs';

const WRAPPER = 'claudeCode.claudeProcessWrapper';
const around = value => `{\n  "${ENV_KEY}": ${value}\n}\n`;

test('a comma before a bracket stays inside a string; commas after the last item are still read', async () => {
  const value = 'list, ] and, } and ,// not a comment';
  const { ide, id, read } = editor(around(`[{ "name": "MY_OWN", "value": "${value}", }, /* last */ ],`));
  await ide.connect(id);
  assert.deepEqual(variables(read().replace(value, 'kept')), [entry('MY_OWN', 'kept'), POOL]);
  assert(read().includes(`"${value}"`), read());
});

test('of a key written twice the last is read and changed, the first stays', async () => {
  const first = `"${ENV_KEY}": [{ "name": "FIRST", "value": "1" }]`;
  const second = `"${ENV_KEY}": [{ "name": "SECOND", "value": "2" }]`;
  const { ide, id, read } = editor(`{\n  ${first},\n  ${second}\n}\n`);
  await ide.connect(id);
  assert(read().includes(first), read());
  assert.deepEqual(JSON.parse(read())[ENV_KEY], [entry('SECOND', '2'), POOL]);
  assert.equal((await ide.list()).ides.find(i => i.id === id).state, 'connected');
});

test('of a process wrapper written twice the last is the one that counts', async () => {
  const twice = `"${WRAPPER}": "/opt/example/own",\n  "${WRAPPER}": ""`;
  const { ide, read } = editor(`{\n  ${twice},\n  "${ENV_KEY}": [${JSON.stringify(POOL)}]\n}\n`);
  assert.deepEqual(await ide.wrap('/opt/example/pool.sh', '/opt/example/pool.sh'), []);
  assert.equal(JSON.parse(read())[WRAPPER], '/opt/example/pool.sh');
  assert(read().includes(`"${WRAPPER}": "/opt/example/own"`), read());
});

for (const value of ['{ "MY_OWN": "1" }', '"MY_OWN=1"', '5', 'null']) {
  test(`a setting that is ${value}, not a list, is refused and the file stays`, async () => {
    const text = around(value);
    const { ide, id, read, state, backups } = editor(text);
    const plain = new RegExp(`"${ENV_KEY}" in .*settings\\.json is not a list\\. Change it`);
    await assert.rejects(ide.connect(id), plain);
    await assert.rejects(ide.disconnect(id), plain);
    const listed = (await ide.list()).ides.find(i => i.id === id);
    assert.match(listed.error, plain);
    assert.equal(read(), text);
    assert.equal(state(), null);
    assert.deepEqual(backups(), []);
  });
}

test('entries of the user keep every field, their order and their types', async () => {
  const mine = [
    { note: 'first', name: 'N', value: 5, extra: { on: true, list: [1, 'a\nb'] } },
    { value: 'no name' }, 'text', null, { name: 'E' },
  ];
  const { ide, id, read } = editor(around(JSON.stringify(mine)));
  await ide.connect(id);
  assert.equal(JSON.stringify(variables(read())), JSON.stringify([...mine, POOL]));
  assert.equal((await ide.list()).ides.find(i => i.id === id).state, 'connected');
  await ide.disconnect(id);
  assert.equal(JSON.stringify(variables(read())), JSON.stringify(mine));
});

const SHAPES = {
  'no variables yet': '{\n  "a": 1\n}\n',
  'a comment on the last line': '{\n  "a": 1 // one\n}\n',
  'a comma after the last member': '{\n  "a": 1,\n}\n',
  'no member': '{\n}\n',
  'a list of the user': `{\n  "${ENV_KEY}": [\n    { "name": "A", "value": "1" }\n  ],\n  "b": 2\n}\n`,
};
for (const [shape, lf] of Object.entries(SHAPES)) {
  for (const [name, eol] of [['CRLF', '\r\n'], ['LF', '\n']]) {
    test(`what is put into a ${name} file with ${shape} ends its lines the same way`, async () => {
      const { ide, id, read } = editor(lf.replaceAll('\n', eol));
      await ide.connect(id);
      const after = read();
      assert.equal(after.replaceAll(eol, '').match(/[\r\n]/), null, JSON.stringify(after));
      assert(after.includes(POOL.value));
    });
  }
}

test('taking the variables out of a CRLF file leaves it as it was', async () => {
  for (const text of ['{\r\n  "a": 1\r\n}\r\n', '{\r\n  "a": 1 // one\r\n}\r\n']) {
    const { ide, id, read } = editor(text);
    await ide.connect(id);
    await ide.disconnect(id);
    assert.equal(read(), text);
  }
});

const BARE = {
  'a line comment': '{ // note\n}\n',
  'a block comment': '{ /* note */ }\n',
  'comments on lines of their own': '{\n  // one\n  /* two */\n}\n',
  'nothing, with CRLF': '{\r\n}\r\n',
  'a comment, with CRLF': '{\r\n  // note\r\n}\r\n',
};
for (const [shape, text] of Object.entries(BARE)) {
  test(`an object with no members but ${shape} keeps what stands between its braces`, async () => {
    const { ide, id, read } = editor(text);
    await ide.connect(id);
    const after = read(), inside = text.slice(1, text.lastIndexOf('}')).trimEnd();
    assert(after.startsWith(`{${inside}`), JSON.stringify(after));
    assert.deepEqual(parseValue(after)[ENV_KEY], [POOL]);
    if (text.includes('\r\n')) assert.equal(after.replaceAll('\r\n', '').match(/[\r\n]/), null, JSON.stringify(after));
  });
}

for (const [shape, value] of [['not a list', '5'], ['not readable', '[ "open']]) {
  test(`a connect refused because the setting is ${shape} has not installed the extension`, async () => {
    const { ide, id, bin, home } = editor(around(value), { id: 'kiro', extension: false });
    const ran = join(home, 'installed');
    writeFileSync(join(bin, 'kiro'), `#!/bin/sh\necho "$@" > "${ran}"\n`, { mode: 0o755 });
    assert.equal((await allEditors()).find(i => i.id === id).cli, join(bin, 'kiro'), 'never run a real editor');
    await assert.rejects(ide.connect(id));
    assert.equal(existsSync(ran), false);
  });
}
