// What is sent to the user's chat: in order, and retried while Telegram cannot be reached.

import { within } from './telegram-link.mjs';
import { richOf } from './telegram-rich.mjs';
import { inParts, toHtml } from './telegram-text.mjs';

const MAX_QUEUE = 100, MAX_MESSAGES = 1000;
const NO_PREVIEW = { link_preview_options: { is_disabled: true } };

const MAX_REMADE = 1;                 // new topics for one message; then it goes into the main window

/** @param link from createLink() @param wait (ms) @param menu (chat) the buttons under the text field
 *  @param topics gives createTopics() @param reads (text, chat, own): how it reads in the topic of its chat, or elsewhere */
export function createOutbox({ link, wait, menu, topics, reads }) {
  const { call } = link;
  const queue = [];
  const messages = new Map();           // Telegram message id -> the chat it is about, for replies
  let sending = false;

  const remember = (m, chat) => {
    if (!m?.message_id || !chat) return;
    messages.set(m.message_id, chat);
    if (messages.size > MAX_MESSAGES) messages.delete(messages.keys().next().value);
  };
  const threaded = thread => (thread ? { message_thread_id: thread } : {});
  const rich = html => ({ rich_message: { html } });
  /** What a message says where it goes. @param html how the whole of it reads, or what makes that of the words */
  function looks(text, html, chat, own) {
    const words = topics().on() && chat ? reads(text, chat, !!own) : text;
    if (typeof html === 'function') return { words, html: html(words) };
    if (!html) return { words, html: richOf(words) };
    return { words, html: words.length > text.length ? richOf(words.slice(0, -text.length)) + html : html };    // its name comes first
  }
  /** The topic of a chat, for a message that lost its topic so many times. */
  const topicOf = (chat, lost) => (chat && lost <= MAX_REMADE ? topics().of(chat) : null);
  /** What is about a chat never goes where another is answered. */
  const apart = (chat, run) => (chat ? within.run(null, run) : run());

  /** Sends or edits a formatted message now, as plain text if Telegram does not take the formatting.
   *  @param plain what is different then */
  async function now(method, given, { html, plain, ...extra } = {}, chat = null, lost = 0) {
    const own = await topicOf(chat, lost), to = looks(given, html, chat, own);
    const base = { chat_id: link.cfg.chatId, ...threaded(own), ...extra }, ask = (as, body) => apart(chat, () => call(as, body));
    if (topics().on()) {
      try { return await ask(method === 'sendMessage' ? 'sendRichMessage' : method, { ...base, ...rich(to.html) }); } catch (e) {
        if (chat && await topics().lost(e, chat)) return now(method, given, { html, plain, ...extra }, chat, lost + 1);
        if (![400, 404].includes(e.code) || /not modified/.test(e.message)) throw e;
      }
    }
    Object.assign(base, NO_PREVIEW, plain);
    try { return await ask(method, { ...base, text: toHtml(to.words), parse_mode: 'HTML' }); } catch (e) {
      if (e.code !== 400 || /not modified/.test(e.message)) throw e;
      return ask(method, { ...base, text: to.words.slice(0, 4096) });
    }
  }

  /** @param extra what Telegram takes, and `html`, how the whole of it reads where there are topics; `after`: what it waits for
   *  @returns the message; `id` is there once Telegram has it, and `delivered` called; `trying`: is sent; `dropped` takes it back */
  function push(text, { html, after, ...extra } = {}, chat = null) {
    if (!link.cfg.chatId) return null;
    const m = { text, html, after, extra, chat, chatId: link.cfg.chatId, id: null, thread: within.getStore(), lost: 0 };
    queue.push(m);
    if (queue.length > MAX_QUEUE) queue.shift();
    within.run(null, pump);            // what is answered now is only where this one goes
    return m;
  }
  async function send(m) {
    await m.after;
    const own = await topicOf(m.chat, m.lost), { words, html } = looks(m.text, m.html, m.part ? null : m.chat, own);
    // Every message without buttons of its own brings the ones under the text field, in case they were lost.
    const base = { chat_id: m.chatId, ...threaded(m.chat ? own : m.thread), ...(m.extra.reply_markup ? {} : menu(own && m.chat)), ...m.extra };
    const x = await (topics().on() && !m.old ? call('sendRichMessage', { ...base, ...rich(html) })
      : call('sendMessage', { ...base, ...NO_PREVIEW, ...(m.plain ? { text: words } : { text: toHtml(words), parse_mode: 'HTML' }) }));
    m.id = x?.message_id;
    return x;
  }
  /** One that is not taken whole goes the old way: in parts, the buttons under the last. */
  function takeApart(m) {
    if (queue[0] !== m) return;          // disconnected meanwhile
    const all = inParts(m.text), last = all.pop() ?? m.text, { reply_markup: _, ...extra } = m.extra;
    const before = all.map((text, i) => ({ ...m, text, extra, old: true, part: i > 0, delivered: null }));
    Object.assign(m, { text: last, old: true, part: before.length > 0 });
    queue.splice(0, 1, ...before, m);
  }
  /** Whether the message is done with. False: it is tried again. */
  async function failed(m, e) {
    if (m.chat && await topics().lost(e, m.chat)) {         // to a new topic
      m.lost++;
      return false;
    }
    if ([400, 404].includes(e.code) && topics().on() && !m.old) {       // a kind of message it did not take
      takeApart(m);
      return false;
    }
    if (e.code === 400 && !m.plain) {      // formatting it did not take
      m.plain = true;
      return false;
    }
    link.error = e.code === 403 ? 'The bot is blocked in Telegram. Unblock it to get messages.' : e.message;
    if (e.code >= 400 && e.code < 500 && e.code !== 429) return true;
    await wait((e.retryAfter || 5) * 1000);
    return false;
  }
  async function next(m) {
    if (m.chatId !== link.cfg.chatId || m.dropped) return true;
    try {
      m.trying = send(m);
      remember(await m.trying, m.chat);
      link.error = null;
    } catch (e) { return failed(m, e); }
    return 'sent';
  }
  async function pump() {
    if (sending) return;
    sending = true;
    try {
      while (queue.length && link.cfg.chatId) {
        const m = queue[0], done = await next(m);
        if (done && queue[0] === m) queue.shift();
        if (done === 'sent') m.delivered?.();
      }
    } finally { sending = false; }
  }

  return {
    push, now, remember,
    chatOf: id => messages.get(id),
    knows: id => messages.has(id),
    edit: (id, text, buttons) => now('editMessageText', text, { message_id: id, reply_markup: { inline_keyboard: buttons } }),
    /** @param kind 'photo' or 'document' */
    async upload(kind, blob, name, { silent, chat, ...options } = {}) {
      const form = new FormData();
      const own = await topicOf(chat, 0);
      form.set('chat_id', String(link.cfg.chatId));
      if (own) form.set('message_thread_id', String(own));
      if (silent) form.set('disable_notification', 'true');
      form.set(kind, blob, name);
      return apart(chat, () => call(kind === 'photo' ? 'sendPhoto' : 'sendDocument', form, options));
    },
    clear() {
      queue.length = 0;
      messages.clear();
    },
  };
}
