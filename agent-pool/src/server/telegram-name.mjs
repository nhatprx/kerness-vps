// The bot goes by the name of the chat that is open in it, and by its own again after that. Telegram allows only
// a few renames in a while; the one that counts is then made when it allows it.

import { plainLabel } from './telegram-chats.mjs';

const MAX_MS = 2 ** 31 - 1;       // what a timer takes

/** @param t the parts of the bot (telegram.mjs) */
export function createName({ link, out, chats }) {
  let naming = null, timer = null;

  /** What it should be called now, or null to leave it. */
  function wanted() {
    if (link.cfg.topicMode) return link.cfg.ownName;      // the topics have the names
    const c = chats.current();
    if (c) return plainLabel(c).slice(0, 64);
    return link.cfg.current ? null : link.cfg.ownName;
  }
  async function rename() {
    for (;;) {
      const want = wanted(), { token, name, ownName } = link.cfg;
      if (!token || !want || want === (name ?? ownName)) return;
      if (ownName == null) await link.save({ ownName: (await link.call('getMyName')).name });
      await link.call('setMyName', { name: want });
      await link.save({ name: want });
    }
  }
  function later(e) {
    if (!e.retryAfter) return;
    const m = Math.ceil(e.retryAfter / 60), c = chats.current();
    out.push(`Telegram limits how often a bot is renamed, so its name changes in ${m < 90 ? `${m} min` : `${Math.round(m / 60)} h`}.${
      c ? ` You are in **${plainLabel(c)}**.` : ''}`, { disable_notification: true });
    timer = setTimeout(take, Math.min(e.retryAfter * 1000 + 1000, MAX_MS));
    timer.unref?.();
  }
  function take() {
    clearTimeout(timer);
    timer = null;
    naming ??= rename().catch(later).finally(() => { naming = null; });
    return naming;
  }

  return {
    take,
    /** Before the link is given up. */
    async giveBack() {
      clearTimeout(timer);
      await naming;
      const { ownName, name } = link.cfg;
      if (ownName && name && name !== ownName) await link.call('setMyName', { name: ownName }).catch(() => {});
    },
  };
}
