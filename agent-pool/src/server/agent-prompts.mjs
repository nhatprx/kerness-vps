// What Claude Code is about to ask its user, and which of it is asked in Telegram.

import { basename } from 'node:path';

export function createAgentPrompts({ chats, telegram, deliver }) {
  /** Whether a session is a chat of the pool. */
  async function inPool(id) {
    if (!chats.list().some(c => c.id === id)) await chats.scan();
    return chats.list().some(c => c.id === id);
  }

  /** The answer for the hook. Null: let Claude Code ask on the computer only. */
  return async function onAsk(j, signal) {
    const id = String(j.session_id || '');
    if (!deliver.runner.busy(id)) {
      if (!telegram.options.prompts && !telegram.awaits(id)) return null;
      if (!(await inPool(id)) || !telegram.follows(id)) return null;       // not in the pool, or not followed
    }
    const found = chats.list().find(c => c.id === id) || { id, agent: 'Claude', title: '' };
    const chat = { ...found, project: found.project || basename(String(j.cwd || '')) };   // a new chat has no name yet
    return telegram.ask(chat, { tool: String(j.tool_name || ''), input: j.tool_input, signal });
  };
}
