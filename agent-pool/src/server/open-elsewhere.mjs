// A chat that is open on the computer where Telegram cannot write to it, such as in a terminal. The user decides whether
// it is closed there, and it never is while the agent is at work.

const UNSURE = 'it could not be told whether the chat is still open on the computer, which may be too busy. Send this again '
  + 'in a moment, or close the chat there first.';

/** @param reachable () => whether Telegram can write to a chat that is opened in an editor from now on */
export function createOpenElsewhere({ chats, telegram, openChats, reachable }) {
  async function refuseAtWork(id) {
    const last = (await chats.conversation(id))?.turns.at(-1);
    if (!last || last.answer || last.stopped) return;
    throw new Error('the agent is at work in this chat on the computer, where Telegram cannot write to it. '
      + 'Nothing was stopped. Send this again when it has answered.');
  }
  return {
    /** Open in an editor since before messages could get in there: once it is opened again, they do. */
    fromBefore: async (chat, state) => state === 'open' && reachable() && (await openChats.inEditor(chat.id) ?? chat.where === 'IDE'),
    /** Whether the user has to say first that a message can go there. @param sure as in pass() of deliver.mjs */
    asks(state, sure, oneOff) {
      if (state === 'unsure' && sure === true) throw new Error(UNSURE);      // they said so of what was seen before
      return state === 'open' || state === 'unsure' ? sure !== true : state === 'unknown' && !sure && !oneOff;
    },
    /** @param over () => whether the message was dropped meanwhile */
    async ask(chat, msg, state, over) {
      if (state === 'open') await refuseAtWork(chat.id);
      if (!over()) telegram.offer(chat, msg, { open: state === 'open' });
    },
    /** Looks again whether it is at work: the user may have gone on there since they were asked. */
    async close(id, over) {
      await refuseAtWork(id);
      if (over() || await openChats.close(id)) return;
      throw new Error('it could not be closed on the computer. Close it there and send this again.');
    },
    /** How to go on with it at the computer, once it was closed there. */
    howBack(chat) {
      const history = chat.where === 'IDE' ? ' from the chat history of your editor, or' : '';
      return `\n\nBack at the computer, open this chat again${history} with:\n\`claude --resume ${chat.id}\``;
    },
  };
}
