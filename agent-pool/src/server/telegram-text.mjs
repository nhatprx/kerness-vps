// Text for Telegram: the Markdown of agents as its HTML, in messages it takes.

import { createHash } from 'node:crypto';
import { prose } from './words.mjs';

const PART = 3500;
export const MAX_PARTS = 6;

const escHtml = s => s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;');
const LINK = /\[([^\]\n]+)\]\(([^\s()"]+(?:\([^\s()"]*\)[^\s()"]*)*)\)/g;
const quoted = q => `<blockquote>${q.replace(/^&gt; ?/gm, '').trimEnd()}</blockquote>${q.endsWith('\n') ? '\n' : ''}`;
function inline(s) {
  // Code is set aside first, so that nothing in it is taken for formatting, and put back as plain words.
  const code = [], bold = t => `<b>${t.replace(/\*\*/g, '')}</b>`;
  return escHtml(s.replace(/\0/g, '').replace(/`([^`\n]+)`/g, (_, t) => `\0${code.push(t) - 1}\0`))
    .replace(LINK, (_, t, to) => (/^https?:\/\//.test(to) ? `<a href="${to}">${t}</a>` : t))   // a file: Telegram cannot open it
    .replace(/^#{1,6}\s+(.+)$/gm, (_, t) => bold(t))
    .replace(/\*\*([^*\n]+)\*\*/g, (_, t) => bold(t))
    .replace(/^([ \t]*)[-*+] (?=\S)/gm, '$1• ')
    .replace(/^ {0,3}([-*_])( ?\1){2,}[ \t]*$/gm, '')
    .replace(/(?:^&gt; ?.*(?:\n|$))+/gm, quoted)
    .replace(/\0(\d+)\0/g, (_, n) => escHtml(code[n]));
}
// Two frames are ours: "fold", what the user asked to see of a request, a few lines that open with a tap; "said", what they typed.
const FRAMES = /^(```(?:fold|said)\n[\s\S]*?\n```)$/m;
const framed = p => `<blockquote${p.startsWith('```fold') ? ' expandable' : ''}>${escHtml(p.slice(8, -4))}</blockquote>`;
/** The Markdown agents write, as Telegram's HTML. */
export function toHtml(md) {
  const plain = p => (prose(p) === p.trim() ? p : prose(p));
  return md.split(FRAMES).map((p, i) => (i % 2 ? framed(p) : inline(plain(p)))).join('');
}
const ROW = /^\s*\|.*\|\s*$/, UNDER_HEAD = /^\s*\|(\s*:?-+:?\s*\|)+\s*$/;
const cells = l => l.trim().replace(/^\||\|$/g, '').split(/(?<!\\)\|/).map(c => c.trim().replace(/\\\|/g, '|'));
const unbold = t => t.replace(/\*\*/g, '');
function point(head, [first, ...rest]) {
  const named = (c, k) => c && `   ${head[k + 1] ? `${unbold(head[k + 1])}: ` : ''}${c}`;
  return [`• **${unbold(first)}**`, ...rest.map(named).filter(Boolean)];
}
/** Telegram has no tables: each row becomes a point, its other cells under it with the names of their columns. */
export function tables(md) {
  const out = [], lines = md.split('\n');
  let fence = false;
  for (let i = 0; i < lines.length; i++) {
    if (/^\s*```/.test(lines[i])) fence = !fence;
    if (fence || !ROW.test(lines[i]) || !UNDER_HEAD.test(lines[i + 1] || '')) {
      out.push(lines[i]);
      continue;
    }
    const head = cells(lines[i]);
    for (i += 2; i < lines.length && ROW.test(lines[i]); i++) out.push(...point(head, cells(lines[i])));
    i--;
  }
  return out.join('\n');
}
/** The first `max` characters of a text, or one less where that would cut an emoji in two. */
const startOf = (text, max) => text.slice(0, text.length > max && /[\uD800-\uDBFF]/.test(text[max - 1]) ? max - 1 : max);
/** For JSON.stringify: Telegram refuses a message in which a cut left half an emoji. */
export const wholeText = (key, value) => (typeof value === 'string' ? value.toWellFormed() : value);
/** Splits at line ends, closing and reopening a code block that a cut goes through. */
export function split(text, max = PART) {
  const parts = [];
  let cur = '', fence = false, open = '';
  const flush = () => {
    if (cur.trim()) parts.push(fence ? cur + '```' : cur.trimEnd());
    cur = fence ? open + '\n' : '';
  };
  for (let line of text.split('\n')) {
    while (line.length > max) {
      const start = startOf(line, max);
      flush();
      cur += start + '\n';
      line = line.slice(start.length);
    }
    if (cur.length + line.length > max) flush();
    cur += line + '\n';
    if (!/^\s*```/.test(line)) continue;
    fence = !fence;
    open = line.trim();
  }
  fence = false;
  flush();
  return parts;
}
/** A long text as the messages it takes, and no more than Telegram should show of it. */
export function inParts(text) {
  const all = split(tables(text)), shown = all.slice(0, MAX_PARTS);
  if (all.length > MAX_PARTS) shown[MAX_PARTS - 1] += '\n\n… Too long for Telegram. The rest is in the chat itself.';
  return shown;
}
export const cut = (t, n) => (t.length > n ? startOf(t, n).trimEnd() + ' …' : t);
/** A bot cannot write in the user's name: their words stand in a frame, so that they are not taken for the agent's. */
export const quote = t => '```said\n' + t.trim().replace(/^```/gm, '') + '\n```';
/** What buttons carry in place of an id: they take 64 bytes at most. */
export const keyOf = id => createHash('sha256').update(id).digest('hex').slice(0, 12);

/** Several messages as one. */
export const joined = list => ({ text: list.map(m => m.text).filter(Boolean).join('\n\n'), images: list.flatMap(m => m.images || []) });
