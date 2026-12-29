// Asks Telegram for what the user did, over and over, so that nothing on this computer is opened to the internet.

import { randomBytes } from 'node:crypto';

const PASSING = /^(Could not reach|Another program|The bot token)/;
const WANTED = { timeout: 25, allowed_updates: ['message', 'callback_query', 'stopped_message_generation'] };

function reason(e) {
  if (e.code === 409) return 'Another program is using this bot. Make a separate bot for Agent Pool.';
  return e.code === 401 ? 'The bot token no longer works. Disconnect and paste a new one.' : e.message;
}

/** @param take (update, run) does what an update asks for, in turn @param onUpdate (update) */
export function createPolling({ link, wait, take, onUpdate }) {
  let abort = null;

  async function poll(signal) {
    let offset = link.cfg.offset ?? undefined;
    async function round() {
      const list = await link.call('getUpdates', { ...WANTED, offset }, { signal, timeout: 40_000 });
      if (PASSING.test(link.error || '')) link.error = null;
      // Noted before acting on them: a command must not run again if the app quits right after.
      if (list.length) await link.save({ offset: list.at(-1).update_id + 1 });
      for (const u of list) {
        if (signal.aborted) return;
        offset = u.update_id + 1;
        take(u, async () => { if (!signal.aborted) await onUpdate(u); });
      }
    }
    while (!signal.aborted) {
      try { await round(); } catch (e) {
        if (signal.aborted) return;
        link.error = reason(e);
        await wait(e.code === 401 ? 60_000 : 5000, signal);
      }
    }
  }

  return {
    start() {
      abort?.abort();
      abort = new AbortController();
      if (!link.cfg.chatId) link.code = randomBytes(12).toString('hex');
      poll(abort.signal);
    },
    stop() {
      abort?.abort();
      abort = null;
    },
  };
}
