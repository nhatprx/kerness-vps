// How answers and the quota read as rich messages.
import assert from 'node:assert/strict';
import { test } from 'node:test';
import { quotaHtml } from '../src/server/telegram-quota-look.mjs';
import { answerHtml, draftHtml, richOf } from '../src/server/telegram-rich.mjs';

const LONG = 'Words that go on. '.repeat(40).trim();
const TAGS = 'p|b|i|code|pre|a|ul|ol|li|table|tr|th|td|h3|h4|blockquote|details|summary|footer|tg-thinking';
/** Every tag is one of ours and is closed in order. */
function wellFormed(html) {
  const open = [];
  for (const [, end, tag, rest] of html.matchAll(/<(\/?)([\w-]+)([^>]*)>/g)) {
    if (tag === 'br' || rest.endsWith('/')) continue;
    assert.match(tag, new RegExp(`^(${TAGS})$`));
    if (end) assert.equal(open.pop(), tag, html);
    else open.push(tag);
  }
  assert.deepEqual(open, []);
  return html;
}

test('a short answer is shown as it is', () => {
  assert.equal(wellFormed(answerHtml('All **done**.\n\n- a\n- b', { note: 'Finished, 3s' })),
    '<p>All <b>done</b>.</p><ul><li>a</li><li>b</li></ul><footer>Finished, 3s</footer>');
});
test('a long one: what it comes to, the points folded, what it closes with', () => {
  const html = wellFormed(answerHtml(`It works.\n\n- **Mac:** ${LONG}\n- **Windows:** ${LONG}\n\n## Figures\n\n| a | b |\n|---|---|\n| 1 | 2 |\n\nShall I go on?`));
  assert.deepEqual([...html.matchAll(/<summary>(.*?)<\/summary>/g)].map(m => m[1]), ['Mac', 'Windows', 'Figures']);
  assert.match(html, /^<p>It works\.<\/p><details>/);
  assert.match(html, /<th>a<\/th>.*<td>2<\/td>.*<\/details><p>Shall I go on\?<\/p>$/);
});
test('nothing of a long answer is lost', () => {
  const words = Array.from({ length: 400 }, (_, i) => `word${i}`), text = words.map((x, i) => x + (i % 9 ? ' ' : '.\n\n')).join('');
  const html = wellFormed(answerHtml(`${text}\n1. one\n   - in it\n\n     more of it\n2. two\n> quoted\nend`));
  for (const x of [...words, 'one', 'in it', 'more of it', 'two', 'quoted', 'end']) assert(html.includes(x), x);
});
test('what an agent wrote cannot become a tag, and a file is no link', () => {
  const html = wellFormed(answerHtml('<b>x</b> `<i>` [f](src/a.js) [g](https://example.com/?a=1&b=2) [h](javascript:alert(1)) </details>'));
  assert.equal(html, '<p>&lt;b&gt;x&lt;/b&gt; <code>&lt;i&gt;</code> f <a href="https://example.com/?a=1&amp;b=2">g</a> h &lt;/details&gt;</p>');
  assert.match(wellFormed(richOf('```fold\n<a> & b\n```')), /<pre>&lt;a&gt; &amp; b<\/pre>/);
  assert.match(wellFormed(richOf('**You**\n\n```said\n<x>\ny\n```')), /<blockquote>&lt;x&gt;<br>y<\/blockquote>/);
});
test('links and bold words that cross, lists too deep and tables too wide', () => {
  assert.equal(wellFormed(richOf('**[x**](http://a.b) y** [k](https://a.b/**c**)')), '<p><b><a href="http://a.b">x</a> y</b> <a href="https://a.b/**c**">k</a></p>');
  const deep = wellFormed(answerHtml(Array.from({ length: 18 }, (_, i) => `${'  '.repeat(i)}- l${i}`).join('\n')));
  assert(deep.match(/<ul>/g).length <= 5 && deep.includes('l17'));
  wellFormed(answerHtml(`${LONG}\n\n${'- '.repeat(5000)}x`));
  const row = x => `| ${Array.from({ length: 25 }, (_, i) => x + i).join(' | ')} |`, wide = answerHtml(`${row('c')}\n|${'---|'.repeat(25)}\n${row('v')}`);
  assert.equal(wide.match(/<th>/g).length, 20);
  assert(wide.includes('v24') && wide.includes('c24'));
});
test('odd Markdown ends, and is well formed', () => {
  const odd = ['', '-', '- ', '|', '| a |\n|---|', '#', '```', '```\n```\n```', '**', '* * *', '1.', '  - a\n- b\n    - c\n  d', '> ', '**a `b** c`', '\0',
    '- **a:**\n- **b:** c', '- a\n\n\n- b\n1. c', '**a *b** c*'];
  for (const md of odd) for (const text of [md, `${LONG}\n\n${md}\n\n${LONG}`]) wellFormed(answerHtml(text));
  for (let i = 0; i < 60; i++) wellFormed(draftHtml(`A **bold** \`code\` [x](https://example.com)\n- **a:** b`.slice(0, i), ['a <step>']));
});
test('more than Telegram takes is shown as far as it goes, with what it closes with, and says so', () => {
  const rows = `| a | b |\n|---|---|\n${'| x | y |\n'.repeat(700)}`;
  const long = [`${`## Part\n\n${LONG}\n\n`.repeat(100)}`, `${LONG}\n\n${'- x\n'.repeat(700)}`, rows, `${LONG}\n\n`.repeat(60), 'word '.repeat(12_000),
    `1. ${'word '.repeat(12_000)}`, `- a\n${'  - b\n'.repeat(700)}`];
  for (const text of long) {
    const html = wellFormed(answerHtml(`Lead.\n\n${text}\n\nShall I go on?`, { note: 'Finished', said: [LONG] }));
    assert(html.length > 25_000 || html.match(/<(p|li|tr|h4|details)\b/g).length > 400, `${html.length} of ${text.slice(0, 40)}`);
    assert(html.length <= 32_768);
    assert(html.match(/<(p|li|tr|h4|details)\b/g).length < 500);
    assert.match(html, /Too long for Telegram.*<p>Shall I go on\?<\/p><footer>Finished<\/footer>$/);
  }
});
test('the quota: a frame for each account, a heading only for the one in use, and lines that tell the truth', () => {
  const now = new Date(2026, 11, 23, 14, 5).getTime();
  const account = (name, h5, more) => ({ name, provider: 'anthropic', live: { active: false }, quota: { h5, d7: null, h5Reset: now + 6e6 }, ...more });
  const html = wellFormed(quotaHtml({ settings: { threshold: 98 }, stopped: [], accounts: [
    account('<max>', 0.999, { live: { active: true } }), account('b', 0.001), account('c', 1), account('d', 0), account('e', null),
    account('key', 0, { type: 'apikey' }), account('new', 0, { quota: null }), account('x', 0.5, { provider: 'codex' }),
  ] }, 'all', now).replace('<hr/>', ''));
  assert.deepEqual(html.match(/<th .*?<\/th>/g), ['<th colspan="4" align="left"><b>&lt;max&gt;</b> · in use</th>']);
  assert.equal(html.match(/<table/g).length, 8);
  assert.deepEqual(html.match(/<code>.*?<\/code><\/td><td>\d+%/g).map(x => x.replace(/<.*?>/g, '')),
    ['━─────────1%', '━━━━━━━━━━100%', '──────────0%', '━━━━━━━━━━100%', '━━━━━─────50%']);
  assert.match(html, /<h3>Claude<\/h3>.*<h3>Codex<\/h3>.*API key|API key: has no quota.*<h3>Codex/);
  assert.match(html, /no figure yet/);
  assert.match(html, /<footer>Quota left on Wed,? 23 Dec, 14:05\. Renewed every minute while Agent Pool runs\.<\/footer>$/);
  assert.doesNotMatch(html, /[Mm]easured (at )?\d/, 'fresh or of unknown age: nothing to say');
  assert.match(html, /Not measured yet/);
});
test('the quota says when its figures are old', () => {
  const now = new Date(2026, 11, 23, 14, 5).getTime(), at = new Date(2026, 11, 22, 9, 30).getTime();
  const quota = { h5: 0.5, d7: 0.2, h5Reset: now + 6e6, d7Reset: now + 6e7, h5At: at, d7At: now };
  const html = quotaSource => quotaHtml({ accounts: [{ name: 'a', provider: 'anthropic', quota, quotaSource }] }, 'all', now);
  assert.match(html('live'), /<i>Measured Tue 09:30<\/i>/);
  assert.match(html('saved'), /<i>Last known figures, measured Tue 09:30<\/i>/, 'the proxy is off');
  quota.h5At = now;
  assert.doesNotMatch(html('live'), /Measured/);
});
