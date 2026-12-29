// A tap on a button in Telegram. It does not say when it was made, so one made while Agent Pool could not be reached
// arrives like a new one. But Telegram refuses the answer to an old one: answered first, it tells.

const TRIES = 2, MAX_WAIT_S = 30;
export const ANSWER_MS = 10_000;
export const LATE_TAP = 'That tap came in too late, so nothing was done. Tap again if you still want it.';
export const NO_ANSWER = 'Telegram did not answer in time, so nothing was done. Tap again if you still want it.';

export const pause = seconds => new Promise(r => { setTimeout(r, seconds * 1000); });
/** Not reached, a fault of Telegram's own, or asked to wait a little. */
export const passing = e => e.code === 0 || e.code >= 500 || e.retryAfter <= MAX_WAIT_S;

/** Answers the tap `id`, with `text` shown for a moment. Null: in time. Otherwise what to say instead of acting on it. */
export async function answerTap(call, id, text) {
  for (let i = 1; ; i++) {
    try {
      await call('answerCallbackQuery', { callback_query_id: id, ...(text ? { text } : {}) }, { timeout: ANSWER_MS });
      return null;
    } catch (e) {
      if (e.code === 400) return LATE_TAP;
      if (i === TRIES || !passing(e)) return NO_ANSWER;
      await pause(e.retryAfter || 1);
    }
  }
}

/**
 * The Stop button under a message that was given to an agent.
 * @param stop ends the work of the chat the button's key is about: { asked, dropped } @param say puts a message into the chat
 */
export const createStopButton = ({ call, control, stop, say }) => ({
  owns: data => String(data || '').startsWith('x:'),
  async press(q) {
    if (!control()) return void await answerTap(call, q.id, 'Writing to agents is off. Open Agent Pool again to turn it on.');
    const late = await answerTap(call, q.id, 'Stopping…');
    if (late) return say(late);
    if (!control()) return;                       // turned off, or unlinked, while Telegram was answering
    const { asked, dropped } = await stop(q.data.split(':')[1]);
    if (!asked || dropped) say([!asked && 'It is not running any more.', dropped].filter(Boolean).join(' '));
  },
});
