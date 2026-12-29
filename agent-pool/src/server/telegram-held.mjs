// Messages that wait for the user to say which chat they are for, or whether a chat that is open on the computer may
// be closed there.

import { randomBytes } from 'node:crypto';
import { label, plainLabel } from './telegram-chats.mjs';
import { joined, keyOf } from './telegram-text.mjs';

const MAX_HELD = 50, WAITS_MS = 300_000;
const waits = m => Date.now() - m.at < WAITS_MS;

export function createHeld({ out }) {
  const held = new Map();               // key -> { chat?, msg, reply?, at, question, asked }

  /** Asks about a message. The question is kept with it, to be asked again when the window is emptied. */
  function ask(m, question) {
    const key = randomBytes(5).toString('hex'), entry = { ...m, at: Date.now(), question: question(key) };
    held.set(key, entry);
    if (held.size > MAX_HELD) held.delete(held.keys().next().value);
    entry.asked = out.push(...entry.question);
  }

  return {
    /** Which of these chats is it for? */
    askWhich(m, why, choice) {
      ask(m, key => [why, { reply_markup: {
        inline_keyboard: choice.map(c => [{ text: label(c).slice(0, 120), callback_data: `s:${key}:${keyOf(c.id)}` }]),
      } }]);
    },
    /** Only one place can write to a chat at a time: the user decides. */
    offer(chat, msg, { open }) {
      // Written while the last question is still open: one question for all of it.
      for (const [k, h] of held) {
        if (h.chat?.id !== chat.id || !waits(h)) continue;
        msg = joined([h.msg, msg]);
        held.delete(k);
      }
      const about = open
        ? 'This chat is open on the computer. A chat can only go on in one place at a time.\n\n'
          + 'Close it there and send your message now? You can open it again on the computer later, with everything said here.'
        : 'I cannot tell whether this chat is open on the computer. If it is, close it there first: '
          + 'written to from two places, a chat loses messages.';
      const text = open ? 'Close it there and send' : 'It is closed, send now';
      ask({ chat, msg }, key => [
        `**${plainLabel(chat)}**\n${about}`, { reply_markup: { inline_keyboard: [[{ text, callback_data: `r:${key}` }]] } }, chat.id,
      ]);
    },
    /** Gives the message, which waits no longer, or null when it waited too long. */
    take(key) {
      const m = held.get(key);
      held.delete(key);
      return m && Date.now() - m.at <= WAITS_MS ? m : null;
    },
    /** Messages were deleted, those for which gone(id) is true: a question among them is asked again. */
    emptied(gone) {
      for (const h of held.values()) if (h.asked?.id && gone(h.asked.id) && waits(h)) h.asked = out.push(...h.question);
    },
    clear: () => held.clear(),
  };
}
