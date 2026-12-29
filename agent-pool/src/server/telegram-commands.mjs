// The commands the user can type, and the buttons under the text field, which send a word of their own each.

import { MENU } from './telegram-menu.mjs';

export const STALE_S = 300;                      // a command older than this was sent while the app was off
export const isOld = m => !!m.date && Date.now() / 1000 - m.date > STALE_S;

// All of them always: buttons stay on the screen when topics are turned on or off.
const WORDS = new Map([
  [MENU.chats, '/chats'], [MENU.exit, '/exit'], [MENU.model, '/model'], [MENU.mode, '/mode'], [MENU.stop, '/stop'], [MENU.pool, '/pool'],
]);
/** What was typed, with the word of a button as its command. */
export function typed(m) {
  const text = (m.text || m.caption || '').trim(), word = text.replace(/^[^\p{L}/]+/u, '');       // earlier versions began with a symbol
  if (/^Sending: (on|off)$/.test(word)) return '/off';
  if (/^Steps: (on|off)$/.test(word)) return '/steps';
  return WORDS.get(word) ?? text;
}

/** @param t the parts of the bot (telegram.mjs) */
export function createCommands(t) {
  const { link, chats, out } = t;
  const tell = text => { out.push(text, chats.menu()); };

  async function exit() {
    if (t.topics.on()) return tell('There is nothing to leave: each chat has a topic of its own.');
    const c = chats.current(), was = link.cfg.current;
    await chats.pick(null);
    if (!was) return tell('No chat is open here. Tap **Chats** to open one.');
    tell(`You left ${c ? `**${chats.plainLabel(c)}**` : 'the chat'}. Tap **Chats** to open one.`);
  }
  function stop(rest, m) {
    if (!isOld(m)) return t.stop.open();
    tell('That /stop was sent a while ago, so nothing was stopped. Send it again if you still want it.');
  }
  function clear(rest, m) {
    if (isOld(m)) return;
    if (t.topics.on()) return clearTopic();
    t.clear(m.message_id).catch(e => { link.error = e.message; });   // not waited for: polling goes on
  }
  /** All topics share the numbers of their messages, so one is emptied by removing it. */
  async function clearTopic() {
    const c = chats.current();
    if (!c) return tell('Send /clear in the topic of a chat to remove that topic. The chat itself goes on.');
    if (t.prompts.asks(c.id)) return tell('The agent waits for an answer here. Answer it first, then send /clear again.');
    try { await t.topics.remove(c.id); } catch (e) { return tell(`This topic was not removed: ${e.message}`); }
    t.held.emptied(id => out.chatOf(id) === c.id);       // what still waits for an answer is asked again
  }
  function effort(level) {
    const c = chats.current();
    return c && link.cfg.control && level ? t.model.useEffort(c, level) : t.model.ask('');
  }
  function ultracode(rest) {
    const c = chats.here();
    return c && t.model.useUltracode(c, !/off/i.test(rest));
  }
  const list = () => link.call('sendMessage', { chat_id: link.cfg.chatId, ...chats.list() });
  const sounds = () => tell('To stop the sounds, mute this chat in Telegram. '
    + 'What is sent here is chosen in Agent Pool: Settings → Telegram.');
  const help = () => tell(`${chats.sendingText()}${chats.howTo()}`);

  const COMMANDS = {
    exit, stop, clear, effort, ultracode, help,
    start: help, chats: list, last: list, on: sounds, off: sounds,
    model: rest => t.model.ask(rest),
    mode: rest => t.modes.ask(rest),
    steps: () => tell('What agents are doing is always shown while they work.'),
  };
  /** Does what a command says. False: the text is none of ours. */
  return async function command(text, m) {
    if (t.panel.wants(text)) {
      await t.panel.command(text, m.date);
      return true;
    }
    if (await t.quota.command(text)) return true;
    // The whole word: /mode-x is a command of the agent's, not ours.
    const [, name = '', rest = ''] = text.match(/^\/(\w+)(?:@\w+)?(?=\s|$)\s*([\s\S]*)$/) || [], known = name.toLowerCase();
    if (!Object.hasOwn(COMMANDS, known)) return false;
    await COMMANDS[known](rest.trim(), m);
    return true;
  };
}
