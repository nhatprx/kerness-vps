// The Markdown agents write, taken apart into blocks and put together as the HTML of Telegram's rich messages: headings,
// paragraphs, lists, tables and quotes. Everything an agent wrote is escaped, so none of it can become a tag.

export const escHtml = s => s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;');
const LINK = /\[([^\]\n]+)\]\(([^\s()"\0]+(?:\([^\s()"\0]*\)[^\s()"\0]*)*)\)/g;
const MAX_COLUMNS = 20, MAX_DEPTH = 5;      // Telegram takes 16 levels: a list in a list is two, bold words in it one more
/** Words with bold, italics, code and links. A link to a file is its name: Telegram cannot open it. */
export function inline(text) {
  // Code and links are set aside, so that nothing in them is taken for formatting, nor what reaches across their ends.
  const aside = [], put = html => `\0${aside.push(html) - 1}\0`, back = s => s.replace(/\0(\d+)\0/g, (_, n) => aside[n]);
  const link = (_, t, to) => (/^https?:\/\//.test(to) ? put(`<a href="${to}">${back(t.replace(/\*\*/g, ''))}</a>`) : t);
  const marked = escHtml(text.replace(/\0/g, '').replace(/`([^`\n]+)`/g, (_, t) => put(`<code>${escHtml(t)}</code>`)))
    .replace(LINK, link)
    .replace(/\*\*([^*\n]+)\*\*/g, '<b>$1</b>')
    .replace(/(^|[\s(])\*([^\s*][^*\n]*)\*(?=[\s).,;:!?]|$)/gm, '$1<i>$2</i>')
    .replace(/\n/g, '<br>');
  return back(marked);
}

const HEAD = /^ {0,3}#{1,6}\s+(.+?)\s*#*\s*$/, RULE = /^ {0,3}([-*_])( ?\1){2,}\s*$/, QUOTE = /^ {0,3}> ?/;
const ITEM = /^(\s*)([-*+•]|\d{1,4}[.)])\s+(?=\S)/, FENCE = /^\s*```/;
const ROW = /^\s*\|.*\|\s*$/, UNDER_HEAD = /^\s*\|(\s*:?-+:?\s*\|)+\s*$/;
const cells = l => l.trim().replace(/^\||\|$/g, '').split(/(?<!\\)\|/).map(c => c.trim().replace(/\\\|/g, '|'));
const indent = l => l.match(/^\s*/)[0].length;
const isTable = (lines, i) => ROW.test(lines[i]) && UNDER_HEAD.test(lines[i + 1] || '');
const begins = (lines, i) => [HEAD, RULE, QUOTE, ITEM].some(x => x.test(lines[i])) || isTable(lines, i);

function takeTable(lines, i) {
  const rows = [cells(lines[i])];
  for (i += 2; i < lines.length && ROW.test(lines[i]); i++) rows.push(cells(lines[i]));
  return [{ kind: 'table', rows }, i];
}
function takeQuote(lines, i) {
  const text = [];
  for (; i < lines.length && QUOTE.test(lines[i]); i++) text.push(lines[i].replace(QUOTE, ''));
  return [{ kind: 'quote', text: text.join('\n').trim() }, i];
}
/** The lines of one item: its own, and what is further in, also after an empty line. */
function takeItem(lines, i, depth) {
  const [mark, , sign] = lines[i].match(ITEM), at = indent(lines[i]), own = [lines[i].slice(mark.length)];
  for (i++; i < lines.length; i++) {
    const blank = !lines[i].trim();
    if (blank ? !(lines[i + 1]?.trim() && indent(lines[i + 1]) > at) : indent(lines[i]) <= at && begins(lines, i)) break;
    if (!blank && indent(lines[i]) <= at && !own.at(-1).trim()) break;
    own.push(lines[i].slice(Math.min(indent(lines[i]), mark.length)));
  }
  return [{ sign, blocks: blocks(own.join('\n'), depth + 1) }, i];
}
function takeList(lines, i, depth) {
  const at = indent(lines[i]), ordered = /\d/.test(lines[i].match(ITEM)[2]), items = [];
  for (;;) {
    const next = lines[i]?.trim() ? i : i + 1, m = lines[next]?.match(ITEM);
    if (!m || indent(lines[next]) < at || /\d/.test(m[2]) !== ordered) break;
    const [item, end] = takeItem(lines, next, depth);
    items.push(item);
    i = end;
  }
  return [{ kind: 'list', start: ordered ? parseInt(items[0].sign, 10) : null, items }, i];
}
function takeText(lines, i) {
  const text = [lines[i].trim()];
  for (i++; i < lines.length && lines[i].trim() && !begins(lines, i); i++) text.push(lines[i].trim());
  return [{ kind: 'text', text: text.join('\n') }, i];
}
function take(lines, i, depth) {
  if (isTable(lines, i)) return takeTable(lines, i);
  if (HEAD.test(lines[i])) return [{ kind: 'head', text: lines[i].match(HEAD)[1] }, i + 1];
  if (QUOTE.test(lines[i])) return takeQuote(lines, i);
  return ITEM.test(lines[i]) ? takeList(lines, i, depth) : takeText(lines, i);
}
/** Further in than Telegram takes, all is words.
 *  @returns [{ kind: 'head' | 'text' | 'quote', text } | { kind: 'table', rows } | { kind: 'list', start, items: [{ blocks }] }] */
export function blocks(md, depth = 0) {
  if (depth >= MAX_DEPTH) return md.trim() ? [{ kind: 'text', text: md.trim() }] : [];
  const lines = md.split('\n').filter(l => !FENCE.test(l)), out = [];
  for (let i = 0; i < lines.length;) {
    if (!lines[i].trim() || RULE.test(lines[i])) {
      i++;
      continue;
    }
    const [block, next] = take(lines, i, depth);
    out.push(block);
    i = next;
  }
  return out;
}

/** What is past the last column Telegram takes stands together in that one. */
const narrow = r => (r.length <= MAX_COLUMNS ? r : [...r.slice(0, MAX_COLUMNS - 1), r.slice(MAX_COLUMNS - 1).join(' | ')]);
function tableHtml([head, ...rows]) {
  const wide = r => narrow(head.map((_, k) => r[k] || ''));
  const row = (r, tag) => `<tr>${wide(r).map(c => `<${tag}>${inline(c)}</${tag}>`).join('')}</tr>`;
  return `<table bordered striped compact>${row(head, 'th')}${rows.map(r => row(r, 'td')).join('')}</table>`;
}
/** An item that is one paragraph is just its words. */
const itemHtml = ({ blocks: [first, ...rest] }) => {
  const begins = first?.kind === 'text' ? inline(first.text) : html(first);
  return `<li>${begins}${rest.map(html).join('')}</li>`;
};
/** One block as rich HTML. */
export function html(b) {
  if (!b) return '';
  if (b.kind === 'table') return tableHtml(b.rows);
  if (b.kind === 'head') return `<h4>${inline(b.text.replace(/\*\*/g, ''))}</h4>`;
  if (b.kind === 'quote') return `<blockquote>${inline(b.text)}</blockquote>`;
  if (b.kind === 'text') return `<p>${inline(b.text)}</p>`;
  const items = b.items.map(itemHtml).join('');
  return b.start == null ? `<ul>${items}</ul>` : `<ol start="${b.start}">${items}</ol>`;
}
