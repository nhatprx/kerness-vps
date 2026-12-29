// /clear in Telegram: empties the window of the bot, for both sides. The chats with agents are not touched.
//
// Message ids in a private chat rise one by one, so this walks down from the /clear itself. That needs no list and
// also reaches messages from before a restart. Ids that are gone are skipped by Telegram without an error.
// A bot cannot delete what is over 48 hours old: one such message has the whole call refused (400), so a refused
// call is halved until the border is found, and the walk ends there.

const BATCH = 100;                 // ids a call, set by Telegram
const MAX_IDS = 10_000;            // 48 hours at 200 messages an hour, day and night: 100 calls
const MAX_REFUSED = 5;             // single messages refused before the rest counts as too old (a young dice is refused too)
const MAX_MS = 120_000, MAX_MISSES = 3;
const REFUSED = /can't be deleted|DELETE_FORBIDDEN/i;
const GOES_ON = 'Your chats with agents go on as before.';

const inWords = s => {
  if (s < 90) return `${Math.ceil(s)} s`;
  return s < 5400 ? `${Math.ceil(s / 60)} min` : `${Math.ceil(s / 3600)} h`;
};
const why = e => e.code === 429 ? `Telegram limits how fast messages are removed. Send /clear again in ${inWords(e.retryAfter || 60)}.`
  : `${e.message.replace(/\.?$/, '.')} Send /clear again.`;

/** The message at the end. */
function outcome(run, error) {
  if (error) return `This window was not ${run.begun ? 'fully ' : ''}emptied. ${why(error)} ${GOES_ON}`;
  if (run.refused.size) {
    return 'This window was emptied, except for messages Telegram does not let a bot remove, such as those over two days old. '
      + `Remove them in Telegram itself. ${GOES_ON}`;
  }
  return `This window was emptied.${run.cut ? ' If much older messages are left, remove them in Telegram itself.' : ''} ${GOES_ON}`;
}

/**
 * call(method, body): the Bot API. link(): { chatId, token } now. wait(ms). say(text): in order, retried.
 * askAgain(top): sends what waits for an answer once more; nothing is deleted before that is done. Returns ids after
 * `top` that are to go too. emptied(gone): messages were deleted, those for which gone(id) is true.
 * hint(): async, words for the end of the last message.
 * @returns {(id: number) => Promise<void>} empties the window up to this message
 */
export function createClear({ call, link, wait, say, askAgain, emptied, hint }) {
  let target = 0, running = false;

  /** How long to wait before trying again. Throws the error when it is time to give up. */
  function pause(e, run) {
    const missed = !e.code || e.code >= 500;
    if (missed) run.misses++;
    if ((!missed && e.code !== 429) || run.misses >= MAX_MISSES) throw e;
    const ms = missed ? run.misses * 2000 : (e.retryAfter || 5) * 1000;
    if (Date.now() + ms > run.until) throw e;
    return ms;
  }

  /** Does it, again if need be. False when Telegram refuses to delete one of the messages. */
  async function attempt(job, run) {
    for (;;) {
      if (!run.linked()) throw new Error('Disconnected.');
      if (Date.now() > run.until) throw new Error('Telegram takes too long.');
      try {
        await job();
        run.misses = 0;
        return true;
      } catch (e) {
        if (REFUSED.test(e.message)) return false;
        await wait(pause(e, run));
      }
    }
  }

  async function remove(ids, run) {
    const gone = await attempt(() => call('deleteMessages', { chat_id: run.chatId, message_ids: ids }), run);
    run.begun ||= gone;
    return gone;
  }

  /** Deletes from `top` down to `floor`, newest first. */
  async function walk(top, floor, run) {
    run.low = top + 1;
    let copies = [];
    await attempt(async () => { copies = await askAgain(top); }, run);
    for (; copies.length; copies = copies.slice(BATCH)) {
      const ids = copies.slice(0, BATCH);
      if (await remove(ids, run)) ids.forEach(id => run.copies.add(id));
    }
    const halves = [], last = Math.max(floor, top - MAX_IDS + 1);
    let next = top;
    while (halves.length || next >= last) {
      const [high, low] = halves.pop() || [next, Math.max(last, next - BATCH + 1)];
      next = Math.min(next, low - 1);
      const ids = Array.from({ length: high - low + 1 }, (_, i) => high - i);
      if (await remove(ids, run)) { run.low = low; continue; }
      if (high === low) {
        run.refused.add(low);
        if (run.refused.size >= MAX_REFUSED) return;
        continue;
      }
      const middle = Math.floor((high + low) / 2);
      halves.push([middle, low], [high, middle + 1]);       // the newer half is next
    }
    run.cut ||= last > floor;
  }

  return async function clear(id) {
    if (!Number.isInteger(id)) return;
    target = Math.max(target, id);
    if (running) return;                  // the run that is on goes up to this one too
    running = true;
    const { chatId, token } = link();
    const run = {
      chatId, until: Date.now() + MAX_MS, misses: 0, refused: new Set(), copies: new Set(), begun: false, cut: false, low: 0,
      linked: () => link().chatId === chatId && link().token === token,
    };
    let top = 0, error = null, more = '';
    try {
      while (top < target && !error) {
        const floor = top + 1;
        top = target;
        await walk(top, floor, run).catch(e => { error = e; });
        const from = run.low, to = top;
        if (run.linked()) emptied(m => run.copies.has(m) || (m >= from && m <= to && !run.refused.has(m)));
        more = await hint().catch(() => '');       // in here, as another /clear can come meanwhile
      }
      if (run.linked()) say(outcome(run, error) + more);
    } finally {
      running = false;
      target = 0;
    }
  };
}
