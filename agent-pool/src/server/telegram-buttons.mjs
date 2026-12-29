// What the buttons under the bot's messages do. Each gives { notice?, markup? }: what to say to the tap, and the buttons
// the message has from then on. A button carries its kind and the key of the chat or message it is about.


const DONE = { markup: { inline_keyboard: [] } };
const GONE = { notice: 'This chat is no longer in the pool.' };
const OLD_VERSION = () => ({ notice: 'Mute this chat in Telegram instead.' });

/** @param t the parts of the bot (telegram.mjs) */
export function createButtons(t) {
  const { link, chats, out } = t;

  /** A button of a chat that is still there. */
  const ofChat = run => async (key, arg) => {
    const c = chats.byKey(key);
    return c ? await run(c, arg) || {} : GONE;
  };
  /** One that changes something about its agent. */
  const changes = run => ofChat((c, arg) => (link.cfg.control ? run(c, arg) : GONE));

  async function send(m, c) {
    if (!m || !c) return { notice: 'That message is no longer waiting. Send it again.' };
    t.messages.deliver(c, m.msg, !!m.chat);
    return DONE;
  }
  const KINDS = {
    p: (key, arg, data) => ({ notice: t.prompts.press(data) }),
    q: (key, arg, data) => ({ notice: t.prompts.press(data) }),
    r(key) {
      if (!link.cfg.control) return { notice: 'Writing to agents is off. Open Agent Pool again to turn it on.' };
      const m = t.held.take(key);
      return send(m, m?.chat);
    },
    async s(key, arg) {
      if (!link.cfg.control) return { notice: 'Writing to agents is off. Open Agent Pool again to turn it on.' };
      const m = t.held.take(key), c = chats.byKey(arg);
      if (m && c && !m.reply) await chats.pick(c.id);
      return send(m, c);
    },
    h: key => ({ notice: t.files.get(key) }),
    m: changes(async (c, value) => {
      await t.model.use(c, value);
      return DONE;
    }),
    d: changes(async (c, mode) => {
      await t.modes.use(c, mode);
      return DONE;
    }),
    u: changes(async (c, on) => { await t.model.useUltracode(c, on === 'on'); }),
    g: changes(async (c, level) => { await t.model.useEffort(c, level); }),      // the buttons stay: the model may be next
    async w(key) {
      const c = chats.byKey(key);
      if (!c || !chats.canWrite(c)) return { notice: 'This chat cannot be written to.' };
      if (t.topics.on()) {                 // of before there were topics
        await chats.open(c);
        return DONE;
      }
      await chats.pick(c.id);
      out.push(chats.writingTo(c), {}, c.id);
      return DONE;
    },
    o: ofChat(async c => {
      await chats.open(c);
      return t.topics.on() ? { notice: 'It is in its topic now.' } : {};
    }),
    e: ofChat(async (c, skip) => { await chats.open(c, Number(skip) || 0); }),
    // of earlier versions
    send: OLD_VERSION, all: OLD_VERSION, f: OLD_VERSION,
  };

  async function press(data, messageId) {
    const [kind, key, ...rest] = data.split(':');
    if (kind === 'quota') return t.quota.press(data, messageId);
    return Object.hasOwn(KINDS, kind) ? KINDS[kind](key, rest.join(':'), data) : ofChat(() => ({}))(key);
  }
  /** Does what the button says, and answers the tap. */
  return async function onTap(q) {
    const { message } = q, about = { chat_id: link.cfg.chatId, message_id: message.message_id };
    await chats.recall();
    const { notice, markup } = await press(String(q.data || ''), message.message_id).catch(e => ({ notice: e.message }));
    await link.call('answerCallbackQuery', { callback_query_id: q.id, ...(notice ? { text: notice.slice(0, 190) } : {}) }).catch(() => {});
    if (markup) await link.call('editMessageReplyMarkup', { ...about, reply_markup: markup }).catch(() => {});
  };
}
