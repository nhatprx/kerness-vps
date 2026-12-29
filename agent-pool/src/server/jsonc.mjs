// Reads and changes one member of JSON with comments (JSONC), such as an editor's settings.json. The text is
// edited in place, so the user's comments and formatting survive.

// Index of the next significant character at or after i (skips whitespace and comments).
function skip(t, i) {
  for (;;) {
    while (i < t.length && /\s/.test(t[i])) i++;
    if (t.startsWith('//', i)) {
      const n = t.indexOf('\n', i);
      i = n < 0 ? t.length : n + 1;
      continue;
    }
    if (t.startsWith('/*', i)) {
      const n = t.indexOf('*/', i + 2);
      if (n < 0) throw new Error('unterminated comment');
      i = n + 2;
      continue;
    }
    return i;
  }
}

function endOfString(t, i) {            // t[i] === '"'; returns the index after the closing quote
  for (let j = i + 1; j < t.length; j++) {
    if (t[j] === '\\') { j++; continue; }
    if (t[j] === '"') return j + 1;
  }
  throw new Error('unterminated string');
}

function endOfValue(t, i) {
  if (t[i] === '"') return endOfString(t, i);
  if (t[i] === '{' || t[i] === '[') {
    let depth = 0;
    for (let j = i; j < t.length;) {
      j = skip(t, j);
      const c = t[j];
      if (c === '"') { j = endOfString(t, j); continue; }
      if (c === '{' || c === '[') depth++;
      else if (c === '}' || c === ']') { depth--; if (depth === 0) return j + 1; }
      j++;
    }
    throw new Error('unbalanced brackets');
  }
  const m = /^[^,\s}\]\/]+/.exec(t.slice(i));
  if (!m) throw new Error(`unexpected character at ${i}`);
  return i + m[0].length;
}

// The top-level object and its members, with source offsets.
export function scan(t) {
  const open = skip(t, 0);
  if (t[open] !== '{') throw new Error('settings.json is not a JSON object');
  const members = [];
  let i = skip(t, open + 1);
  while (t[i] !== '}') {
    if (t[i] !== '"') throw new Error(`unexpected character at ${i}`);
    const keyStart = i, keyEnd = endOfString(t, i);
    const key = JSON.parse(t.slice(keyStart, keyEnd));
    i = skip(t, keyEnd);
    if (t[i] !== ':') throw new Error(`expected ":" after ${key}`);
    const valueStart = skip(t, i + 1), valueEnd = endOfValue(t, valueStart);
    members.push({ key, keyStart, valueStart, valueEnd });
    i = skip(t, valueEnd);
    if (t[i] === ',') i = skip(t, i + 1);
    else if (t[i] !== '}') throw new Error(`expected "," or "}" after ${key}`);
  }
  return { open, close: i, members };
}

const stripJsonc = s => {
  let out = '';
  for (let i = 0; i < s.length;) {
    const j = skip(s, i);
    if (j > i) {
      out += ' ';
      i = j;
      continue;
    }
    if (s[i] === '"') {
      const e = endOfString(s, i);
      out += s.slice(i, e);
      i = e;
      continue;
    }
    // A comma before a closing bracket is left out; strings were copied whole above, so theirs stay.
    if (s[i] === ',' && /[}\]]/.test(s[skip(s, i + 1)] ?? '')) { i++; continue; }
    out += s[i++];
  }
  return out;
};
export const parseValue = src => JSON.parse(stripJsonc(src));

function indentOf(t, pos) {
  const ls = t.lastIndexOf('\n', pos - 1) + 1;
  return /^[ \t]*/.exec(t.slice(ls))[0];
}

// One line per entry, with every field it has and in its order. Line breaks inside strings stay escaped.
const oneLine = e => JSON.stringify(e, null, 1).replace(/\n\s*/g, ' ');

function formatEntries(entries, indent, eol) {
  if (!entries.length) return '[]';
  const step = indent.includes('\t') ? '\t' : ' '.repeat(Math.max(2, indent.length || 4));
  const inner = indent + (indent ? step.slice(0, indent.length) || step : step);
  const lines = entries.map(e => inner + oneLine(e));
  return `[${eol}${lines.join(`,${eol}`)}${eol}${indent}]`;
}

// Set (entries = array, or a string) or remove (entries = null) one member, leaving the rest of the text alone.
export function setMember(t, entries, key) {
  const eol = /\r?\n/.exec(t)?.[0] ?? '\n';    // what is put in ends its lines as the file does
  const format = indent => typeof entries === 'string' ? JSON.stringify(entries) : formatEntries(entries, indent, eol);
  if (!t.trim()) t = `{${eol}}${eol}`;
  const { open, close, members } = scan(t);
  const idx = members.findLastIndex(m => m.key === key);    // of a key written twice, an editor takes the last
  if (entries === null) {
    if (idx < 0) return t;
    // Remove only the member itself (its own line when it has one) and one comma; comments stay.
    const m = members[idx];
    const nl = t.lastIndexOf('\n', m.keyStart - 1);
    const ownLine = nl >= 0 && /^[ \t]*$/.test(t.slice(nl + 1, m.keyStart));
    const start = ownLine ? nl - (t[nl - 1] === '\r' ? 1 : 0) : m.keyStart;
    const after = skip(t, m.valueEnd);
    if (t[after] === ',') return t.slice(0, start) + t.slice(m.valueEnd, after) + t.slice(after + 1);
    let out = t.slice(0, start) + t.slice(m.valueEnd);
    if (idx > 0) {                                     // it was last: drop the comma after the previous member
      const pc = skip(out, members[idx - 1].valueEnd);
      if (out[pc] === ',') out = out.slice(0, pc) + out.slice(pc + 1);
    }
    return out;
  }
  if (idx >= 0) {
    const m = members[idx];
    return t.slice(0, m.valueStart) + format(indentOf(t, m.keyStart)) + t.slice(m.valueEnd);
  }
  const indent = members.length ? indentOf(t, members[members.length - 1].keyStart) : '    ';
  const member = `${JSON.stringify(key)}: ${format(indent)}`;
  if (!members.length) {    // comments between the braces stay, and ours starts a new line so that none swallows it
    const inside = t.slice(open + 1, close).trimEnd();
    return t.slice(0, open + 1) + inside + `${eol}${indent}${member}${eol}` + t.slice(close);
  }
  const last = members[members.length - 1];
  const after = skip(t, last.valueEnd);
  const hasComma = t[after] === ',';
  let at = hasComma ? after + 1 : last.valueEnd;
  let lead = hasComma ? '' : ',';
  // Keep a comment that ends the last member's line on that line: insert after it.
  const lineEnd = t.indexOf('\n', at);
  if (lineEnd >= 0 && /^[ \t]*(\/\/.*)?\r?$/.test(t.slice(at, lineEnd))) {
    if (!hasComma) { t = t.slice(0, at) + ',' + t.slice(at); lead = ''; }
    at = t.indexOf('\n', at);
    if (t[at - 1] === '\r') at--;
    return t.slice(0, at) + `${eol}${indent}${member}` + t.slice(at);
  }
  return t.slice(0, at) + lead + `${eol}${indent}${member}` + t.slice(at);
}
