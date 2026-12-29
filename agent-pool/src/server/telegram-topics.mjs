// Each chat has a topic of its own in the bot's window, so that what is typed there needs no other address. Telegram has
// to allow topics for the bot; without them the chats are listed and opened as before (telegram-chats.mjs).

import { label, plainLabel } from './telegram-chats.mjs';
import { within } from './telegram-link.mjs';
import { keyOf } from './telegram-text.mjs';

const COLORS = [7322096, 16766590, 13338331, 9367192, 16749490, 16478047];     // those Telegram takes
const SETTINGS = { has_topics_enabled: true, has_topic_sidebar: true, allows_users_to_create_topics: false };
const MAX_TOPICS = 500, AGAIN_MS = 30_000;
const GONE = /thread not found|TOPIC_(ID_INVALID|DELETED|CLOSED)/i;
const nameOf = c => plainLabel(c).slice(0, 128) || 'Chat';
const colorOf = c => COLORS[parseInt(keyOf(c.project || '').slice(0, 6), 16) % COLORS.length];

/** @param t the parts of the bot (telegram.mjs) */
export function createTopics(t) {
  const { link, getChat } = t;
  const making = new Map();             // chat id -> its topic, on its way
  let again = null, lookedAt = 0;

  const on = () => !!link.cfg.chatId && link.cfg.topicMode;
  const known = id => (Object.hasOwn(link.cfg.topics, id) ? link.cfg.topics[id] : null);
  const chatOf = thread => (thread ? Object.keys(link.cfg.topics).find(id => link.cfg.topics[id].thread === thread) ?? null : null);
  function keep(id, topic) {
    const rest = Object.entries(link.cfg.topics).filter(([x]) => x !== id);
    return link.save({ topics: Object.fromEntries([...rest, ...(topic ? [[id, topic]] : [])].slice(-MAX_TOPICS)) });
  }

  async function make(chat) {
    const name = nameOf(chat), about = { chat_id: link.cfg.chatId, name, icon_color: colorOf(chat) };
    const made = await link.call('createForumTopic', about).catch(e => {
      if (e.code !== 400) throw e;                // tried again with the message
      if (Date.now() - lookedAt > AGAIN_MS) look();        // they may have been turned off
      return null;                                // no topic for it: it goes into the main window
    });
    if (!made?.message_thread_id) return null;
    await keep(chat.id, { thread: made.message_thread_id, name });
    return made.message_thread_id;
  }
  /** The topic goes by the name of its chat, which changes. */
  function rename(chat, topic) {
    const name = nameOf(chat);
    if (name === topic.name || !label(chat)) return;
    keep(chat.id, { ...topic, name }).catch(() => {});
    link.call('editForumTopic', { chat_id: link.cfg.chatId, message_thread_id: topic.thread, name }).catch(() => {});
  }

  /** Asks Telegram for topics, until it has answered. Returns whether that changed anything. */
  async function start() {
    clearTimeout(again);
    lookedAt = Date.now();
    const { token } = link.cfg;
    if (!token || !link.cfg.chatId) return false;
    try {
      await link.call('setMySettings', SETTINGS).catch(e => { if (!e.code || e.code >= 429) throw e; });
      const topicMode = !!(await link.call('getMe')).has_topics_enabled;
      if (link.cfg.token !== token || topicMode === link.cfg.topicMode) return false;
      await link.save({ topicMode, ...(topicMode ? { current: null } : {}) });     // no chat is open where each has a topic
      return true;
    } catch (e) {
      if (link.cfg.token === token) again = setTimeout(look, Math.max(AGAIN_MS, (e.retryAfter || 0) * 1000)).unref();
      return false;
    }
  }
  /** The same, and the user is told of a change. */
  async function look() {
    if (await start()) t.linking.topicsChanged();
  }

  return {
    on, start, look, chatOf,
    /** The topic of a chat, without making one. */
    known: id => (on() ? known(id)?.thread ?? null : null),
    /** The topic of a chat, made if there is none. Null: it has none, and the main window is used. */
    async of(id) {
      if (!on()) return null;
      const topic = known(id), chat = getChat(id);
      if (topic) {
        if (chat) rename(chat, topic);
        return topic.thread;
      }
      if (!chat) return null;
      if (!making.has(id)) making.set(id, make(chat).finally(() => { making.delete(id); }));
      return making.get(id);
    },
    /** Whether a message was refused because its topic is not there any more. It is then forgotten. */
    async lost(e, id) {
      if (e.code !== 400 || !GONE.test(e.message) || !known(id)) return false;
      await keep(id, null);
      return true;
    },
    /** Removes the topic of a chat with all that is in it. The next message makes a new one. */
    async remove(id) {
      const topic = known(id);
      if (!topic) return;
      await link.call('deleteForumTopic', { chat_id: link.cfg.chatId, message_thread_id: topic.thread })
        .catch(e => { if (!GONE.test(e.message)) throw e; });
      await keep(id, null);
    },
    /** The chat of the topic that is being answered in now. */
    here: () => chatOf(within.getStore()),
  };
}
