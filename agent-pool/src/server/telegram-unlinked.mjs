// What the bot answers while it is not linked: that its link has to be used. Anyone can write to a bot, so the answer
// says nothing about whose it is, and how often it is given is limited.

const NOT_LINKED = 'This bot is not linked yet. Open it with the link shown in Agent Pool: Settings > Telegram.';
const AGAIN_MS = 60_000;
const MAX_CHATS = 100;

/** @param call (method, body) => asks Telegram */
export function createUnlinked({ call, now = Date.now }) {
  const answered = new Map();      // chat id -> when, the oldest first
  return {
    /** Not waited for: the message with the right code may be next. */
    answer(message) {
      if (message?.chat?.type !== 'private' || !message.text) return;
      const { id } = message.chat, at = now();
      for (const [chat, then] of answered) if (at - then >= AGAIN_MS) answered.delete(chat);
      // With that many in one minute the others get none: forgetting one early would answer it twice.
      if (answered.has(id) || answered.size >= MAX_CHATS) return;
      answered.set(id, at);
      call('sendMessage', { chat_id: id, text: NOT_LINKED }).catch(() => {});     // written again, it is tried again
    },
  };
}
