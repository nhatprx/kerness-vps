// How an answer is turned into what Telegram shows.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { tables, toHtml } from '../src/server/telegram.mjs';
import { inWords, prose, risks } from '../src/server/words.mjs';

const html = [
  ['bold around inline code', '**Đã sửa (nhánh `fix/x`)**', '<b>Đã sửa (nhánh fix/x)</b>'],
  ['nothing is formatted inside code', '**a** & `**x** <y>`', '<b>a</b> &amp; **x** &lt;y&gt;'],
  ['a heading is bold', '## Head **b** `c`', '<b>Head b c</b>'],
  ['only web links are links', '[a.mjs:3](src/a.mjs#L3) [w](https://x.y/z?a=1&b=2)',
    'a.mjs:3 <a href="https://x.y/z?a=1&amp;b=2">w</a>'],
  ['lists and quotes', '- a\n  * b\n> q1\n> q2\nz', '• a\n  • b\n<blockquote>q1\nq2</blockquote>\nz'],
  ['a fold block can be expanded', '```fold\nx<y\n**k**\n```', '<blockquote expandable>x&lt;y\n**k**</blockquote>'],
  ['dollars and lone stars stay', '$1 $& 5 * 3 ** 2', '$1 $&amp; 5 * 3 ** 2'],
];

test('markdown becomes Telegram HTML', async t => {
  for (const [name, markdown, expected] of html) await t.test(name, () => assert.equal(toHtml(markdown), expected));
});

test('code is left out of prose, except short commands', () => {
  assert.equal(prose('Run:\n```sh\nnpm start\n```\nok'), 'Run:\nnpm start\nok');
  assert.equal(prose('A\n```js\na\nb\n```\nB'), 'A\n\nB\n\n(The code is in the chat on the computer.)');
  assert.equal(prose('plain'), 'plain');
});

const calls = [
  ['Bash', { command: 'rm x', description: 'Remove x' }, 'Remove x'],
  ['Bash', { command: 'ls' }, 'Run a command'],
  ['Read', { file_path: '/a/b/c/d.js' }, 'Read the file c/d.js'],
  ['shell', '{"cmd":"ls"}', 'Run a command'],
  ['mcp__git_hub__make_pr', {}, 'Use make pr (git hub)'],
  ['WebFetch', { url: 'https://a.b/c' }, 'Open a.b'],
];

test('tool calls are put into words', () => {
  for (const [tool, input, expected] of calls) assert.equal(inWords(tool, input), expected);
});

test('commands that can lose work are named', () => {
  assert.deepEqual(risks('cd x && rm -rf y; git  push && ls'), ['rm', 'git push']);
  assert.deepEqual(risks('ls form'), []);
});

test('a table becomes a list', () => {
  assert.match(tables('| A | B |\n|---|---|\n| x | y |'), /^• \*\*x\*\*\n {3}B: y$/);
});
