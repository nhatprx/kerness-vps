// How the messages of the pool reach Telegram: one is edited in place, and what a tap has done is shown even when
// Telegram fails for a moment.

import { ANSWER_MS, answerTap, passing, pause } from './telegram-tap.mjs';

const TRIES = 3;
const CONTROL_OFF = 'Changing things from here is off. Open Agent Pool again to turn it on.';

/** A view as Telegram takes it. `say` is what a tap has done. */
function message({ title, lines, rows, say }, control) {
  const lead = say ? `${say}\n\n` : '';
  const time = new Date().toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', hour12: false });
  const body = [...lines, '', !control && CONTROL_OFF, `As of ${time}.`].filter(l => typeof l === 'string').join('\n');
  return {
    text: `${lead}${title}\n${body.replace(/\n{3,}/g, '\n\n')}`.slice(0, 4096).toWellFormed(),
    entities: [{ type: 'bold', offset: lead.length, length: title.length }],
    link_preview_options: { is_disabled: true },
    reply_markup: { inline_keyboard: rows.filter(r => r.length) },
  };
}

/** @param moved told when a message is replaced by a new one: (old id, new id) */
export function createPoolMessages({ call, chat, control, moved }) {
  async function send(method, body) {
    for (let i = 1; ; i++) {
      try { return await call(method, body); } catch (e) {
        if (i === TRIES || !passing(e)) throw e;
        await pause(e.retryAfter || i);
      }
    }
  }
  /** Edits the message `to`, or sends one when there is none, it was deleted, or a result cannot be put into it. */
  async function show(to, view) {
    if (!to.chat || to.chat !== chat()) return;
    const body = { chat_id: to.chat, ...message(view, control()) };
    if (to.id) {
      try { return void await send('editMessageText', { ...body, message_id: to.id }); } catch (e) {
        if (/not modified/.test(e.message)) return;
        if (e.code !== 400 && !view.say) throw e;
      }
    }
    const sent = await send('sendMessage', body);
    moved(to.id, sent.message_id);
    to.id = sent.message_id;
  }
  /** Shown while something takes its time. The work goes on whether it arrives or not. */
  async function progress(to, title) {
    const view = { title, lines: ['One moment.'], rows: [] };
    if (to.chat !== chat()) return;
    try { await call('editMessageText', { chat_id: to.chat, message_id: to.id, ...message(view, control()) }, { timeout: ANSWER_MS }); }
    catch { /* the result is sent all the same */ }
  }
  return { send, show, progress, answer: (id, text) => answerTap(call, id, text) };
}
