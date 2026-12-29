// What the user writes to the bot: a command, an answer to a question of an agent, or a message for the agent of a chat.

import { OFF } from './telegram-chats.mjs';
import { createCommands, isOld, typed } from './telegram-commands.mjs';

const ALBUM_MS = 1000, MAX_CHOICE = 30;
const OLD = 'That message was sent a while ago, when Agent Pool was off, so it was not passed on. Send it again if you still want it.';
const NO_CHAT = 'No Claude Code chat is running in the pool right now, so there is nothing to write to.';

/** @param t the parts of the bot (telegram.mjs) */
export function createMessages(t) {
  const { link, chats, out, files, getChat, getChats } = t;
  const command = createCommands(t);
  const albums = new Map();   // several pictures sent together come as one message each: id -> those so far

  /** Not waited for: it can take a minute, and buttons go on meanwhile. @param msg { text, images: [{ type, data }] } */
  async function deliver(chat, msg, closed) {
    try { await t.sendToAgent(chat, msg, closed); } catch (e) {
      out.push(`**${chats.plainLabel(chat)}**\nNot sent: ${e.message}`, {}, chat.id);
    }
  }
  function whichChat(msg, { to, lost }) {
    const choice = getChats().filter(chats.canWrite).slice(0, MAX_CHOICE);
    if (!choice.length) return out.push(NO_CHAT, chats.menu());
    const why = lost ? 'I no longer know which chat that message is from. '
      : chats.currentId() ? 'The chat you picked is not in the pool any more. ' : '';
    t.held.askWhich({ msg, reply: !!to }, `${why}Which chat is this for?`, choice);
  }
  /** The message it answers, if any. In a topic each message can be marked as an answer to the one that made the topic. */
  function answered(m) {
    const to = m.reply_to_message;
    if (!t.topics.on() || !to) return to?.message_id;
    const here = t.topics.here(), of = out.chatOf(to.message_id);
    return of && (!here || of === here) ? to.message_id : undefined;          // a topic is never left
  }
  /** What is typed goes to the chat the user picked, until they pick another. Only a reply goes elsewhere, to the
   *  chat of its message, and that does not change the pick. */
  function pass(m, to, msg) {
    const lost = !!to && !out.knows(to);                  // from before a restart
    const chat = lost ? null : getChat(to ? out.chatOf(to) : chats.currentId());
    if (!chat) return whichChat(msg, { to, lost });
    if (!msg.images.length && t.prompts.typed(chat.id, msg.text)) return;
    out.remember(m, chat.id);
    deliver(chat, msg);
  }
  async function onText(m, pictures = []) {
    const text = typed(m), to = answered(m);
    if (await command(text, m)) return;
    if (!text && !pictures.length) return out.push('Only text and pictures can be sent to an agent.');
    if (isOld(m)) return out.push(OLD);
    if (to && !pictures.length && t.prompts.reply(to, text)) return;
    if (!link.cfg.control) return out.push(OFF, chats.menu());
    let images;
    try { images = await Promise.all(pictures.map(files.picture)); } catch (e) { return out.push(`Not sent: ${e.message}`); }
    pass(m, to, { text, images });
  }

  function onPicture(m) {
    if (!link.cfg.control) return onText(m);
    const id = m.media_group_id;
    if (!id) return onText(m, [m]);
    if (albums.has(id)) return void albums.get(id).push(m);
    const all = [m];
    albums.set(id, all);
    setTimeout(() => {
      albums.delete(id);
      t.updates.inTurn(() => onText({ ...m, caption: all.map(x => x.caption).filter(Boolean).join('\n') }, all));
    }, ALBUM_MS);
  }

  /** Telegram's own lines, such as that a message was pinned. */
  const isNotice = m => !!m.pinned_message || Object.keys(m).some(k => k.startsWith('forum_topic_'));
  return {
    deliver,
    async onMessage(m) {
      if (isNotice(m)) return;
      await chats.recall();
      return m.photo || m.document ? onPicture(m) : onText(m);
    },
  };
}
