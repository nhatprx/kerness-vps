// The chats that are open in an editor and can be written to there: the app's side of route-wrapper.mjs.
// Where they find each other: editor-door.mjs.

import { randomUUID } from 'node:crypto';
import { createServer } from 'node:net';
import { createDoor } from './editor-door.mjs';

const DIALS_MS = 4500, OPENS_MS = 15_000;      // the programs look for the app every 3 s; the door opens soon after the start

/**
 * @param before (session) => Promise: resolves when the chat may be opened in the editor
 * @param moved  (): something was said in an open chat
 * @param ended  (session, again): a turn was over; again() says whether the next one has begun since
 * @param words  (session, piece, fresh): the agent is writing this; fresh: it begins something new
 * @param closed (session): it is not open there any more
 */
export function createRoutes({ sock, before, moved, ended, closed, words }) {
  const links = new Set();     // { session, write, acks }
  const door = createDoor(sock);
  const sends = new Map();     // key of a message without an answer yet -> its link
  const launch = randomUUID();
  const madeAt = Date.now();
  let openedAt = null;
  let server = null, n = 0, models = null;     // models: as Claude Code last listed them
  /** Never the same twice: a program in the editor outlives the app. */
  const nextKey = () => `${launch}-${++n}`;
  function keep(l, m) {
    if (Array.isArray(m.models)) models = l.models = m.models;
    if (m.model) l.model = m.model;
  }
  const find = id => [...links].reverse().find(l => l.session === id);

  const gone = id => { if (id && !find(id)) closed?.(id); };

  function greeted(l, m) {
    Object.assign(l, { session: m.session || null, turns: !!m.turns, seen: Date.now() });
    links.add(l);
    keep(l, m);
    if (m.starting) Promise.resolve(l.session && before(l.session)).catch(() => {}).then(() => l.write({ go: 1 }));
  }
  function movedOn(l, m) {
    const { turn } = l;
    l.seen = Date.now();
    moved?.();
    if (m.ended && l.session) ended?.(l.session, () => l.turn !== turn);
  }
  function acknowledged(l, m) {
    if (m.model) l.model = m.model;
    l.acks.get(m.ack)?.(m);
    l.acks.delete(m.ack);
  }
  /** One line of a program in an editor. */
  function hear(l, m) {
    if (m.prove) l.write({ proof: door.prove(String(m.prove).slice(0, 100)) });
    else if (m.hello) greeted(l, m);
    else if (m.models) keep(l, m);
    else if (typeof m.words === 'string') { if (l.session) words?.(l.session, m.words, !!m.fresh); }
    else if (m.begun) l.turn++;
    else if (m.moved) movedOn(l, m);
    else if (m.session) l.session = m.session;
    else if (m.ack) acknowledged(l, m);
    else if (m.model) l.model = m.model;
  }
  function take(s) {
    const l = { session: null, turn: 0, acks: new Map(), write: o => s.write(JSON.stringify(o) + '\n') };
    let buf = '';
    s.setEncoding('utf8');
    s.on('data', d => {
      const ls = (buf + d).split('\n');
      buf = ls.pop();
      for (const x of ls) {
        let m;
        try { m = JSON.parse(x) || {}; } catch { continue; }
        hear(l, m);
      }
    });
    s.on('error', () => {});
    s.on('close', () => {
      links.delete(l);
      for (const f of l.acks.values()) f(null);
      gone(l.session);
    });
  }
  /** Asks an open chat to change or say something. @param read (answer): what to resolve with; nothing: it failed */
  function asked(id, what, ms, read) {
    const l = find(id), k = nextKey();
    return new Promise((ok, no) => {
      const fail = m => {
        clearTimeout(t);
        l?.acks.delete(k);
        no(new Error(m?.error || 'the editor did not take it. Reload its window and try again.'));
      };
      const t = setTimeout(fail, ms);
      if (!l) return fail();
      l.acks.set(k, m => {
        const got = m && read(m);
        if (!got) return fail(m);
        clearTimeout(t);
        ok(got);
      });
      l.write({ ...what, n: k });
    });
  }

  return {
    async listen() {
      if (server) return;
      const s = createServer(take);
      await door.open(s);
      s.on('error', () => {});
      server = s;
      openedAt = Date.now();
    },
    has: id => !!find(id),
    /** After a start of the app: until an open chat has found it again, or had the time to. */
    async found(id) {
      const early = () => Date.now() < (openedAt ? openedAt + DIALS_MS : madeAt + OPENS_MS);
      while (!find(id) && early()) await new Promise(done => { setTimeout(done, 100); });
    },
    /** The chats that are open there, as the proxy lists its sessions. It forgets one that is idle for an hour, and this does not. */
    sessions: () => [...links].filter(l => l.session).map(l => ({ session: l.session, active: false, lastSeen: l.seen })),
    /** Puts a message into the open chat. Resolves with { busy, turns }: whether the agent was at work, and its turns are reported. */
    send(id, { text, images = [] }) {
      const l = find(id), k = nextKey();
      const content = [...images.map(i => ({ type: 'image', source: { type: 'base64', media_type: i.type, data: i.data } })), ...(text ? [{ type: 'text', text }] : [])];
      return new Promise((ok, no) => {
        const fail = m => {
          clearTimeout(t);
          l?.acks.delete(k);
          sends.delete(k);
          no(new Error(m?.error || 'the editor did not take it. Reload its window and send this again.'));
        };
        // It may wait for a run in the background to end. Given up, it must not arrive after all.
        const t = setTimeout(() => {
          l?.write({ drop: k });
          fail();
        }, 70_000);
        if (!l) return fail();
        l.acks.set(k, m => {
          if (!m || m.error) return fail(m);
          clearTimeout(t);
          sends.delete(k);
          ok({ busy: !!m.busy, turns: l.turns });
        });
        sends.set(k, l);
        l.write({ send: k, content });
      });
    },
    /** { models: [{ value, id, name, about }], model }; models null when none were ever listed. */
    models: id => ({ models: find(id)?.models || models, model: find(id)?.model || null }),
    /** Changes the model of the open chat, from its next step on. */
    setModel: (id, value) => asked(id, { setModel: value }, 15_000, m => m.model),
    /**
     * How the open chat is set: { effort, ultracode, ultracodeOk, mode }, after `change` ({ effortLevel, ultracode, mode },
     * any of them) when given. Without a change it is null when the chat does not say.
     */
    state(id, change) {
      const got = asked(id, { state: change || {} }, change ? 15_000 : 2000, m => m.state);
      return change ? got : got.catch(() => null);
    },
    /** Takes back every message Claude Code does not have yet, or those for one chat: each is refused with `why`. */
    withdraw(why, id) { for (const [k, l] of sends) if (!id || l.session === id) l.write({ drop: k, why }); },
    interrupt(id) {
      const l = find(id);
      l?.write({ interrupt: 1 });
      return !!l;
    },
    close() {
      server?.close();
      server = null;
      for (const l of links) l.write({ bye: 1 });
    },
  };
}
