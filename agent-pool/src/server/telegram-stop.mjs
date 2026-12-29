// Stopping the agent of a chat from Telegram.

import { plainLabel } from './telegram-chats.mjs';

/** @param t the parts of the bot (telegram.mjs) */
export function createStop(t) {
  const { chats, out, cancelRun, dropWaiting } = t;

  /** Stops what runs in a chat. What waited for that must not start by itself: it is dropped, and `dropped` says so. */
  async function run(id) {
    const back = id ? dropWaiting(id) : 0, asked = !!id && await cancelRun(id), n = await back;
    const were = n === 1 ? ['message that was', 'was'] : ['messages that were', 'were'];
    return { asked, dropped: n ? `${n} ${were[0]} waiting ${were[1]} not sent.` : '' };
  }
  function outcome(working, asked) {
    if (working) return asked ? 'Stopping…' : 'The agent is at work where Telegram cannot reach it, such as in a terminal. Stop it there.';
    return asked ? 'Nothing seems to be running in this chat. If something was, it is stopped now.' : 'Nothing is running in this chat.';
  }
  return {
    run,
    /** /stop: the chat that is open here. */
    async open() {
      const chat = chats.here();
      if (!chat) return;
      if (!chats.canWrite(chat)) {
        return void out.push('This chat can only be read here, so its agent cannot be stopped from Telegram.', chats.menu());
      }
      // Stopped first, and in any case: an agent can be busy without having said so. The rest is only for the words.
      const seen = chats.seenAtWork(chat.id), { asked, dropped } = await run(chat.id);
      const working = seen || await chats.isAtWork(chat).catch(() => false);
      out.push(`**${plainLabel(chat)}**\n${outcome(working, asked)}${dropped && ` ${dropped}`}`, chats.menu(), chat.id);
    },
  };
}
