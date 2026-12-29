// What an agent is doing, shown in the topic of its chat while it does it: its last step, and its words as it writes them.
// Telegram shows such a draft for half a minute, so it is sent again until the answer is there.

import { answerHtml, draftHtml } from './telegram-rich.mjs';
import { prose } from './words.mjs';

const TICK_MS = 300, APART_MS = 1000;     // one draft at a time, whatever the number of chats
const STAYS_MS = 20_000, MAX_SAID = 20, MAX_WORDS = 20_000;
const QUIET_MS = 30 * 60_000;             // nothing was heard of it for so long: it may have died
const MAX_REFUSED = 3;                    // drafts of one turn, in a row
const SOON_MS = 5000;                     // an answer does not wait longer for a draft that is on its way

/** @param t the parts of the bot (telegram.mjs) */
export function createLive(t) {
  const { link, chats, sent, topics } = t;
  const all = new Map();        // chat id -> { draft, steps, said, words, begun, at, heard, dirty, busy, refused, instead }
  let quietUntil = 0, off = false, busy = false, number = Math.floor(Math.random() * 1e6);

  function of(id) {
    if (!all.has(id)) all.set(id, { draft: ++number, steps: [], said: [], words: '', begun: null, at: 0, dirty: true, busy: null, refused: 0 });
    return Object.assign(all.get(id), { heard: Date.now() });
  }
  const html = l => draftHtml(l.words || l.said.at(-1) || '', l.words ? ['Writing'] : l.steps);

  function due(id, l) {
    const since = Date.now() - l.at;
    return topics.known(id) && l.refused < MAX_REFUSED && Date.now() - l.heard < QUIET_MS && (l.dirty ? since >= APART_MS : since >= STAYS_MS);
  }
  async function show(id, l) {
    Object.assign(l, { dirty: false, at: Date.now() });
    const chat = t.getChat(id);
    try {
      await link.call('sendRichMessageDraft', {
        chat_id: link.cfg.chatId, message_thread_id: topics.known(id), draft_id: l.draft, rich_message: { html: html(l) },
        ...(chat && chats.canWrite(chat) ? { can_stop: true } : {}),
      }, { timeout: SOON_MS });
      Object.assign(l, { refused: 0, instead: null });
    } catch (e) {
      if (e.retryAfter) quietUntil = Date.now() + e.retryAfter * 1000;
      if (e.code === 404) off = true;              // a Telegram that does not know drafts
      if (e.code !== 400 && e.code !== 404) return;
      l.refused++;
      l.instead?.();
      l.instead = null;
    }
  }
  async function tick() {
    if (busy || off || !topics.on() || Date.now() < quietUntil) return;
    for (const id of all.keys()) if (!sent.atWork.has(id)) all.delete(id);       // it ended without an answer
    const next = [...all].filter(([id, l]) => due(id, l)).sort(([, a], [, b]) => a.at - b.at)[0];
    if (!next) return;
    busy = true;
    next[1].busy = show(...next).finally(() => { busy = false; });
    await next[1].busy;
  }
  setInterval(tick, TICK_MS).unref();

  return {
    /** The agent of a chat was given something to do. @param instead says so when Telegram takes no draft */
    begin(id, at = Date.now(), instead = null) {
      if (off || all.get(id)?.refused >= MAX_REFUSED) return false;
      const l = of(id);
      Object.assign(l, { begun: at, dirty: true, instead: instead || l.instead });
      return true;
    },
    step(id, s) {
      const l = of(id);
      l.dirty = true;
      l.words = '';
      if (s.full) l.said = [...l.said, prose(s.full)].slice(-MAX_SAID);
      else l.steps = [...l.steps, s.text].slice(-1);
    },
    /** A piece of what it is writing. @param fresh whether it begins something new */
    words(id, piece, fresh) {
      if (!topics.known(id) || t.follow.followedSince(id) == null) return;
      const l = of(id);
      Object.assign(l, { words: ((fresh ? '' : l.words) + piece).slice(-MAX_WORDS), dirty: true });
    },
    /** The answer is there. Returns what is shown of it, and what to wait for so that no draft comes after it. */
    end(id, answer, at) {
      const l = all.get(id);
      all.delete(id);
      if (l) l.instead = null;
      const text = prose(answer), said = (l?.said || []).filter(x => x && x !== text);
      return { html: answerHtml(answer, { note: noteOf(l, at), said }), ready: l?.busy || null };
    },
    /** Whether this is the draft of what the chat does now. */
    isDraft: (id, draft) => all.get(id)?.draft === draft,
    clear: () => all.clear(),
  };
}
const HOUR = 3600;
function noteOf(l, at) {
  const s = l?.begun ? Math.round((at - l.begun) / 1000) : 0;
  if (s < 1 || s > 24 * HOUR) return 'Finished';
  if (s < 60) return `Finished, ${s}s`;
  return s < HOUR ? `Finished, ${Math.round(s / 60)}m` : `Finished, ${Math.floor(s / HOUR)}h ${Math.round(s % HOUR / 60)}m`;
}
