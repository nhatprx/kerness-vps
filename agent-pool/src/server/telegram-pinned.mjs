// The quota in one pinned message of the main window: kept up to date, without buttons. Telegram does not let a bot hold
// the user from unpinning it, so it is pinned again, and sent again when it was deleted.

import { quotaHtml } from './telegram-quota-look.mjs';

const EVERY_MS = 20_000, OLD_MS = 45_000;       // unchanged figures get a new time after this, so at least once a minute
const NOT_THERE = /message to (edit|pin) not found|MESSAGE_ID_INVALID/i;
const withoutTime = html => html.replace(/<footer>.*<\/footer>/, '');

/** @param t the parts of the bot (telegram.mjs) */
export function createPinned({ link, topics, overview }) {
  let shown = { html: '', at: 0 }, running = null, quietUntil = 0, over = null;
  const chat = () => ({ chat_id: link.cfg.chatId });
  const rich = html => ({ rich_message: { html } });

  async function put(html) {
    const m = await link.call('sendRichMessage', { ...chat(), ...rich(html), disable_notification: true });
    if (!m?.message_id) return;
    shown = { html, at: Date.now() };
    await link.save({ pinned: m.message_id });
    await pin();
  }
  const pin = () => link.call('pinChatMessage', { ...chat(), message_id: link.cfg.pinned, disable_notification: true });

  /** False: the message is gone. */
  async function update(html) {
    if (withoutTime(html) === withoutTime(shown.html) && Date.now() - shown.at < OLD_MS) return true;
    try { await link.call('editMessageText', { ...chat(), message_id: link.cfg.pinned, ...rich(html) }); } catch (e) {
      if (NOT_THERE.test(e.message)) return false;
      if (!/not modified/.test(e.message)) throw e;
    }
    shown = { html, at: Date.now() };
    return true;
  }
  async function look() {
    const o = await overview();
    if (!topics.on() || !o?.accounts?.length) return;
    const html = quotaHtml(o, 'all');
    if (!link.cfg.pinned || !await update(html)) return put(html);
    const { pinned_message: now } = await link.call('getChat', chat());
    // Telegram names the newest pinned message: one the user pinned later stays that, so it is pinned again only once for it.
    if (now?.message_id === link.cfg.pinned || (now && now.message_id === over)) return;
    await pin();
    over = now?.message_id ?? null;
  }
  /** One look at a time. What fails is tried again at the next. */
  function keep() {
    if (!topics.on() || Date.now() < quietUntil) return;
    const failed = e => { quietUntil = Date.now() + (e.retryAfter || 0) * 1000; };
    running ??= look().catch(failed).finally(() => { running = null; });
    return running;
  }
  setInterval(keep, EVERY_MS).unref();
  return { keep };
}
