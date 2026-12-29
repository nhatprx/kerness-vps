// The agent chats running through the pool, and their answers as they are written.
//
// The proxy knows the session id of every request (/teamclaude/chats). Claude Code and Codex, in a
// terminal or an IDE, keep each session in a transcript on this machine under that same id. This joins
// the two: which chats are in the pool, what they are called, where they run, their steps and the final
// answer of each turn. Transcripts are only read. A chat on another device has none here: see tap.mjs.

import { findClaude, findCodex, readLine } from './transcripts.mjs';
import { createTyped, readUser } from './user-lines.mjs';
import { inWords } from './words.mjs';
import { open, stat } from 'node:fs/promises';
import { basename } from 'node:path';

export { readLine };

const ID = /^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$/i;   // ids come from request headers and go into paths
const TAIL = 512 * 1024;             // read at first sight, for the name and the folder
const CHUNK = 8 * 1024 * 1024;
const MISS_MS = 20_000;              // how long "no transcript" is believed
const PAIR_MS = 150;                 // a queued message and the line that takes it out again are written this close
const MAX_KNOWN = 2000;
const RECALLED_MS = 3600_000;        // as long as the proxy knows a chat that is idle
const NEW_MS = 60_000;               // but a chat this new may just not have written it yet

export function createChats({ getSessions, onAnswer, onUser, onStep, onResult }) {
  // session id -> chat. Kept with how far it was read, also when the proxy forgets it: a chat that comes back
  // (after a weekend, a proxy restart) must not have its old answers reported again.
  const known = new Map();
  const missed = new Map();   // session id -> { first, last }: when no transcript was found
  const recalled = new Map(); // session id -> when the user wrote to it, though nobody else knew it any more
  let running = null;

  async function readPart(file, from, to) {
    const h = await open(file, 'r');
    try {
      const buf = Buffer.alloc(to - from);
      const { bytesRead } = await h.read(buf, 0, buf.length, from);
      return buf.subarray(0, bytesRead);
    } finally { await h.close(); }
  }

  /** Reads what was added to the transcript; only whole lines are taken. */
  async function follow(c) {
    await read(c);
    if (!c.typed?.unsure) return;
    await new Promise(r => setTimeout(r, PAIR_MS));
    await read(c);
    c.typed.settle();
  }
  async function read(c) {
    const { size } = await stat(c.file);
    const first = c.offset == null;
    if (first && size > TAIL && c.kind === 'codex') {   // its first line says where it runs
      const head = (await readPart(c.file, 0, TAIL)).toString('utf8');
      take(c, head.slice(0, Math.max(0, head.indexOf('\n'))));
    }
    if (first || size < c.offset) c.offset = Math.max(0, size - TAIL);
    let partial = first && c.offset > 0;                // starts in the middle of a line
    while (c.offset < size) {
      const buf = await readPart(c.file, c.offset, Math.min(size, c.offset + CHUNK));
      const end = buf.lastIndexOf(10);
      if (end < 0) {
        if (buf.length < CHUNK) break;
        c.offset += buf.length;
        partial = true;
        continue;
      }
      const lines = buf.subarray(0, end).toString('utf8').split('\n');
      if (partial) { lines.shift(); partial = false; }
      for (const l of lines) take(c, l);
      c.offset += end + 1;
    }
  }
  function take(c, line) {
    if (line && onUser) {
      // Tool results are the user's lines too, and large: not looked into.
      const u = line.includes('"tool_use_id"') ? null : readUser(c.kind, line);
      if (u?.cwd) c.cwd ??= u.cwd;
      c.typed ??= createTyped(x => onUser(view(c), x));
      c.typed.line(line, u, c.oneOff);
    }
    const r = line && readLine(c.kind, line);
    if (!r) return;
    if (r.name) c.name = r.name;
    if (r.auto) c.auto = r.auto;
    if (r.cwd) c.cwd = r.cwd;
    if (r.where) c.where = r.where;
    if (r.oneOff != null) c.oneOff = r.oneOff;
    for (const s of r.steps || []) {
      if (s.id) {
        c.calls ??= new Map();
        c.calls.set(s.id, s);
        if (c.calls.size > 50) c.calls.delete(c.calls.keys().next().value);
      }
      onStep?.(view(c), { text: s.tool ? inWords(s.tool, s.input) : s.text, full: s.full, at: s.at });
    }
    for (const id of r.results || []) { const s = c.calls?.get(id); if (s) { c.calls.delete(id); onResult?.(c.id, s); } }
    if (r.answer) { c.answeredAt = r.answer.at; onAnswer(view(c), r.answer); }
  }
  const view = c => ({
    id: c.id, agent: c.kind === 'codex' ? 'Codex' : 'Claude',
    where: c.oneOff ? null : c.where || null,   // a one-off run is not open anywhere
    title: c.name || c.auto || '', project: c.cwd ? basename(c.cwd.replace(/[\\/]+$/, '').replace(/\\/g, '/')) : '',
    active: c.active, lastSeen: c.lastSeen, answeredAt: c.answeredAt ?? null,
  });

  async function scan() {
    const live = new Map();
    for (const [id, at] of recalled) if (Date.now() - at > RECALLED_MS) recalled.delete(id);
    const wanted = [...recalled].map(([session, lastSeen]) => ({ session, active: false, lastSeen }));
    for (const s of [...await getSessions(), ...wanted]) {
      if (!ID.test(s.session || '')) continue;
      const e = live.get(s.session);     // one client session can be several conversations (subagents)
      live.set(s.session, { active: !!(e?.active || s.active), lastSeen: Math.max(e?.lastSeen || 0, s.lastSeen || 0) });
    }
    for (const [id, c] of known) if (!(c.live = live.has(id)) && known.size > MAX_KNOWN) known.delete(id);
    for (const id of missed.keys()) if (!live.has(id)) missed.delete(id);
    for (const [id, s] of live) {
      let c = known.get(id);
      if (!c?.file) {
        const m = missed.get(id);
        if (m && m.last - m.first >= NEW_MS && Date.now() - m.last < MISS_MS) continue;
        const claude = await findClaude(id), file = claude || await findCodex(id);
        if (!file) { missed.set(id, { first: m?.first ?? Date.now(), last: Date.now() }); continue; }
        known.set(id, c = { offset: null, ...c, id, file, kind: claude ? 'claude' : 'codex' });
      }
      Object.assign(c, s, { live: true });
      try { await follow(c); } catch { c.file = null; }   // moved or removed: looked up again next time
    }
  }

  /** Looks once; calls that overlap share one look. */
  const look = () => running ??= scan().finally(() => { running = null; });

  return {
    /** Where a chat is kept: { file, cwd, kind, oneOff }, or null. oneOff: last run by `claude -p`, so not open. */
    source: id => { const c = known.get(id); return c?.file ? { file: c.file, cwd: c.cwd, kind: c.kind, oneOff: c.oneOff } : null; },
    /** One chat, also when the proxy has not seen it lately; null when it is not known. */
    get: id => { const c = known.get(id); return c ? view(c) : null; },
    /**
     * The conversation, oldest first: { turns: [{ user?, answer?, stopped?, at }], steps } where `steps` is what the
     * agent did since its last answer. Null when the chat is not known.
     */
    async conversation(id) {
      const c = known.get(id); if (!c?.file) return null;
      const { size } = await stat(c.file), from = Math.max(0, size - CHUNK);
      const lines = (await readPart(c.file, from, size)).toString('utf8').split('\n');
      if (from) lines.shift();
      const turns = []; let steps = [];
      for (const l of lines) {
        if (!l) continue;
        const q = readUser(c.kind, l), u = q?.queued ? null : q, r = q ? null : readLine(c.kind, l);
        if (u?.stopped) { if (turns.length) turns.at(-1).stopped = true; steps = []; }
        else if (u) { turns.push({ user: u.text, at: u.at }); steps = []; }
        else if (r?.answer) {
          const t = turns.at(-1);
          if (t && !t.answer) t.answer = r.answer.text; else turns.push({ answer: r.answer.text, at: r.answer.at });
          steps = [];
        } else for (const s of r?.steps || []) steps.push(s.tool ? inWords(s.tool, s.input) : s.text);
      }
      return { turns, steps: steps.slice(-5) };
    },
    scan: look,
    /** Finds a chat again by its transcript, when the app was started anew or it was idle for long. */
    async recall(id) {
      recalled.set(id, Date.now());            // first: others wait for the same look, and may begin the next one
      missed.delete(id);
      await running?.catch(() => {});          // that look began without it
      await look();
    },
    list: () => [...known.values()].filter(c => c.live).map(view).sort((a, b) => b.lastSeen - a.lastSeen),
  };
}
