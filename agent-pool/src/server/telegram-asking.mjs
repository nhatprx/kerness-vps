// The questions of agents as messages, which are sent at once and not in the queue. In a topic the buttons that decide
// have a color, and what exactly is asked for stands folded in the message itself.

import { createPrompts } from './approvals.mjs';
import { split, tables } from './telegram-text.mjs';
import { blockOf, fold, richOf } from './telegram-rich.mjs';

const SHOWN = 8000;
const STYLES = [[/^p:\w+:a$/, 'success'], [/^p:\w+:d$/, 'danger'], [/^q:\w+:\d+:done$/, 'primary']];
const DETAILS = /^p:\w+:v$/;
function colored(button) {
  const [, style] = STYLES.find(([data]) => data.test(button.callback_data)) || [];
  return style ? { ...button, style } : button;
}

/** @param t the parts of the bot (telegram.mjs) */
export function createAsking({ out, topics }) {
  /** @param details all of what is asked for, as it is */
  async function ask(text, buttons, chat, details) {
    const inTopic = topics.on(), folded = inTopic && !!details && details.length <= SHOWN;
    const rows = (folded ? buttons.map(r => r.filter(b => !DETAILS.test(b.callback_data))) : buttons).filter(r => r.length);
    const html = folded ? words => richOf(words) + fold('Details', blockOf(details)) : null;
    const plain = buttons.length ? { reply_markup: { inline_keyboard: buttons } } : {};       // where the details are not in it
    const markup = rows.length ? { reply_markup: { inline_keyboard: inTopic ? rows.map(r => r.map(colored)) : rows } } : {};
    const m = await out.now('sendMessage', text, { ...markup, html, plain }, chat);
    out.remember(m, chat);
    return m.message_id;
  }
  return createPrompts({
    ask, edit: out.edit,
    say: (text, chat) => split(tables(text)).map(p => out.push(p, {}, chat)).filter(Boolean),
    async file(name, text, chat) {
      out.remember(await out.upload('document', new Blob([text], { type: 'text/plain' }), name, { silent: true, chat }), chat);
    },
  });
}
