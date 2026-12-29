// From a token to a bot that is linked to the user's private chat, and back.

import { commandsFor } from './telegram-menu.mjs';

const TOKEN = /^\d{5,}:[\w-]{30,}$/, NAME_AFTER_MS = 8000;

/** @param t the parts of the bot (telegram.mjs) */
export function createLinking(t) {
  const { link, chats, out, demo } = t;
  const showCommands = () => {
    const list = commandsFor(t.topics.on());
    link.call('setMyCommands', { commands: list.map(([command, description]) => ({ command, description })) }).catch(() => {});
  };
  /** Topics were turned on or off: other commands, other buttons under the text field, and how it works now. */
  function topicsChanged() {
    showCommands();
    const why = t.topics.on() ? 'Agent Pool was updated.' : 'Telegram does not give each chat a topic any more.';
    out.push(`${why} ${chats.howTo()}`, { ...chats.menu(), disable_notification: true });
    t.pinned.keep();
    t.name.take();
  }
  function forget() {
    out.clear();
    t.turns.clear();
    link.error = null;
  }

  return {
    topicsChanged,
    /** A message while no chat is linked: only the one with the code links. */
    async take(m) {
      if (!link.code || m?.chat?.type !== 'private' || m.text !== `/start ${link.code}`) return t.unlinked.answer(m);
      link.code = null;
      link.activeSince = Date.now();
      const chatName = m.from?.username ? '@' + m.from.username : m.from?.first_name || 'Telegram';
      await link.save({ chatId: m.chat.id, chatName, keys: true });
      await t.topics.start();
      showCommands();
      const problem = await t.onLinked().then(() => '', e => `\n\nPrompts of agents, or messages to them, do not work yet: ${e.message} It is tried again every minute.`);
      out.push(`Linked to Agent Pool.\n\n${chats.howTo()}${problem}`, chats.menu());
      t.pinned.keep();
    },
    async init() {
      if (demo || !await link.load()) return;
      if (link.cfg.token) t.polling.start();
      setTimeout(t.name.take, NAME_AFTER_MS).unref();      // when the chats are known
      if (!link.cfg.chatId) return;
      if (!link.cfg.keys) {
        await link.save({ keys: true }).catch(() => {});
        out.push(`Agent Pool was updated. ${chats.howTo()}`, { ...chats.menu(), disable_notification: true });
      }
      showCommands();
      t.topics.look();
    },
    /** The settings of Claude Code are in place: prompts and messages work. */
    ready() {
      if (!link.wasOff || !link.cfg.chatId) return;
      link.wasOff = false;
      link.save({}).catch(() => {});
      out.push('New in Agent Pool: you can answer the prompts of agents and write to them from here.');
    },
    async connect(given) {
      if (demo) throw new Error('Demo mode: Telegram is disabled.');
      const token = String(given || '').trim();
      if (!TOKEN.test(token)) throw new Error('That is not a bot token. It looks like 123456789:AAE… and comes from @BotFather.');
      const me = await link.call('getMe', {}, { token }).catch(e => {
        const unknown = e.code === 401 || e.code === 404;
        throw new Error(unknown ? 'Telegram does not know this token. Copy it again from @BotFather.' : e.message);
      });
      const hook = await link.call('getWebhookInfo', {}, { token });
      if (hook.url) throw new Error('This bot is used by another service (it has a webhook). Make a separate bot for Agent Pool.');
      forget();
      await link.renew(token, me.username);
      t.polling.start();
    },
    async disconnect() {
      await t.name.giveBack();
      t.polling.stop();
      link.code = null;
      forget();
      t.prompts.closeAll();
      link.clear();
      t.held.clear();
      t.sent.clear();
      await link.remove();
    },
  };
}
