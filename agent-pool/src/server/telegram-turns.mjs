// What happens in the chats, as it is shown in Telegram: answers, what the user typed on the computer, and the steps
// of a turn while it runs.

import { MAX_PARTS, cut, inParts, keyOf, quote, split, tables } from './telegram-text.mjs';
import { prose } from './words.mjs';

const STEP_LINES = 12, STEP_EVERY = 5000, MINUTE = 60_000;
const SILENT = { disable_notification: true };

/** @param t the parts of the bot (telegram.mjs) */
export function createTurns(t) {
  const { link, out, chats, follow, sent, files } = t, { followedSince } = follow;
  const live = new Map();               // chat id -> its message with the steps of this turn
  let stepsAt = 0;

  // A copy of a chat begins with all of the original's lines, times included: each is reported once.
  const told = new Set();
  function repeated(at, text) {
    const k = `${at}|${keyOf(text)}`;
    if (told.has(k)) return true;
    told.add(k);
    if (told.size > 5000) told.delete(told.values().next().value);
    return false;
  }

  function answer(chat, a) {
    const since = followedSince(chat.id);      // before the turn ends, which takes the mark away
    sent.turnEnded(chat.id, a.at);
    if (!link.cfg.chatId || since == null || a.at < since || repeated(a.at, a.text)) return;
    t.prompts.settleAll(chat.id, a.at);
    live.delete(chat.id);
    if (t.topics.on()) return inTopic(chat, a);
    show(chat, a.text);
  }
  /** With topics: one message, sent once no draft can come after it. */
  function inTopic(chat, a) {
    const got = chat.remote ? [] : files.buttons(a.text, t.folder(chat), chat.id);
    const { html, ready } = t.live.end(chat.id, a.text, a.at), markup = got.length ? { reply_markup: { inline_keyboard: got } } : {};
    out.push(prose(a.text), { html, after: ready, ...markup }, chat.id);
  }
  function show(chat, text) {
    const got = chat.remote ? [] : files.buttons(text, t.folder(chat), chat.id);
    // With several agents answering, one tap says which of them the next message is for.
    const elsewhere = chats.canWrite(chat) && chat.id !== link.cfg.current;
    const rows = [...got, ...(elsewhere ? [[{ text: 'Write to this chat', callback_data: `w:${keyOf(chat.id)}` }]] : [])];
    inParts(prose(text)).forEach((p, i, shown) => {
      const buttons = i === shown.length - 1 && rows.length ? { reply_markup: { inline_keyboard: rows } } : {};
      out.push(i ? p : `${chats.heading(chat)}\n\n${p}`, buttons, chat.id);
    });
  }

  // What the user types on the computer is shown here too, so that both sides read the same. What they sent from
  // here is on their screen already.
  function said(chat, u) {
    if (!link.cfg.chatId) return;
    if (u.stopped) return sent.turnEnded(chat.id, u.at);
    if (u.at > Date.now() - MINUTE) sent.works(chat.id, u.at);
    if (t.topics.on() && u.at > Date.now() - MINUTE) t.live.begin(chat.id, u.at);
    const typed = sent.foreign(chat.id, u.parts, u.at).join('\n'), since = follow.chosenSince(chat.id);
    if (since == null || u.at < since || repeated(u.at, u.text)) return;
    live.delete(chat.id);         // the steps that follow come below it
    if (!typed) return;
    const from = `**You, on the computer**${t.topics.on() || chat.id === link.cfg.current ? '' : ` · ${chats.plainLabel(chat)}`}\n`;
    split(cut(prose(typed), 3000)).forEach((p, k) => out.push(`${k ? '' : from}${quote(p)}`, SILENT, chat.id));
  }

  // One message per turn, edited as the agent goes on, so that many agents do not flood the chat.
  function step(chat, s) {
    const since = followedSince(chat.id), open = s.full && chat.id === link.cfg.current;
    if (!link.cfg.chatId || since == null || s.at < since || repeated(s.at, s.text)) return;
    if (s.at > Date.now() - MINUTE) sent.works(chat.id, s.at);
    if (t.topics.on()) return t.live.step(chat.id, s);
    if (open) return onTheWay(chat, s.full);
    const l = live.get(chat.id) || { lines: [], count: 0, at: 0 };
    Object.assign(l, { chat, count: l.count + 1, dirty: true });
    l.lines = [...l.lines, s.text.replace(/[*`]/g, '').slice(0, 160)].slice(-STEP_LINES);
    live.set(chat.id, l);
  }
  /** What the agent writes on the way, in the chat that is open here: a message of its own, whole and at once. */
  function onTheWay(chat, full) {
    const text = prose(full).trim();
    if (!text) return;
    live.delete(chat.id);       // the steps that follow come below it
    split(tables(text)).slice(0, MAX_PARTS).forEach(p => out.push(p, SILENT, chat.id));
  }

  async function showSteps(l, text) {
    if (l.message) return out.now('editMessageText', text, { message_id: l.message });
    const m = await out.now('sendMessage', text, SILENT);
    l.message = m.message_id;
    out.remember(m, l.chat.id);
  }
  async function flushSteps() {
    if (Date.now() < stepsAt || !link.cfg.chatId) return;
    const due = [...live.values()].filter(x => x.dirty && !x.busy && Date.now() - x.at >= STEP_EVERY);
    const [l] = due.sort((a, b) => a.at - b.at);
    if (!l) return;
    Object.assign(l, { dirty: false, busy: true, at: Date.now() });
    const more = l.count - l.lines.length, lines = l.lines.map(x => '• ' + x).join('\n');
    try {
      await showSteps(l, `Working: ${chats.heading(l.chat)}\n\n${more > 0 ? `… ${more} earlier\n` : ''}${lines}`);
    } catch (e) {
      if (e.retryAfter) stepsAt = Date.now() + e.retryAfter * 1000;
      if (/message to edit not found/i.test(e.message)) Object.assign(l, { message: null, dirty: true });    // deleted: a new one
    }
    l.busy = false;
  }
  setInterval(flushSteps, 1500).unref();

  // "typing…" while the agent of the open chat is at work
  let typingAt = 0;
  setInterval(() => {
    const id = link.cfg.current, at = sent.atWork.get(id);
    if (!link.cfg.chatId || t.topics.on() || !at || Date.now() < typingAt || Date.now() - at > 10 * MINUTE) return;
    if (t.prompts.asks(id) || followedSince(id) == null) return;
    typingAt = Date.now() + 4000;         // Telegram shows it for five seconds
    link.call('sendChatAction', { chat_id: link.cfg.chatId, action: 'typing' })
      .catch(e => { if (e.retryAfter) typingAt = Date.now() + e.retryAfter * 1000; });
  }, 1000).unref();

  return {
    answer, said, step,
    /** Messages were deleted, those for which gone(id) is true: what is still at work gets a new one. */
    emptied(gone) {
      for (const [id, l] of live) {
        if (l.message && gone(l.message)) Object.assign(l, { message: null, dirty: chats.seenAtWork(id) });
      }
    },
    clear() {
      live.clear();
      t.live.clear();
    },
  };
}
