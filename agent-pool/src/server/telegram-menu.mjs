// The buttons under the text field, and the commands Telegram lists.

import { within } from './telegram-link.mjs';
import { POOL_COMMANDS } from './telegram-pool.mjs';
import { QUOTA_COMMANDS } from './telegram-quota.mjs';

export const MENU = { chats: 'Chats', exit: 'Exit chat', model: 'Model', mode: 'Mode', stop: 'Stop', pool: 'Pool' };
const OPENING = [['chats', 'Open a chat'], ['exit', 'Leave the chat that is open here']];
const IN_A_CHAT = [
  ['model', 'Change the model and effort of this chat'], ['mode', 'Choose what the agent may do without asking'],
  ['stop', 'Stop the work of the agent in the chat that is open here'],
];
const CLEAR = ['clear', 'Empty only this window; the chat with the agent goes on'];

/** With topics nothing has to be opened, and the quota is pinned. */
export const commandsFor = topics => (topics ? [...IN_A_CHAT, CLEAR, ...POOL_COMMANDS]
  : [...OPENING, ...IN_A_CHAT, CLEAR, ...QUOTA_COMMANDS, ...POOL_COMMANDS]);

const keys = (keyboard, hint) => ({
  reply_markup: { keyboard, resize_keyboard: true, is_persistent: true, ...(hint ? { input_field_placeholder: hint } : {}) },
});
/** With topics: what can be done in the topic of a chat, or in the main window. */
export function topicMenu(control, chat) {
  const inChat = control && (chat || within.getStore());
  return keys(inChat ? [[MENU.model, MENU.mode, MENU.stop].map(text => ({ text }))] : [[{ text: MENU.pool }]]);
}
/** Without topics. @param open whether a chat is open @param hint where typing goes */
export const windowMenu = (control, open, hint) => keys([
  [{ text: MENU.chats }, ...(open ? [{ text: MENU.exit }] : [])],
  ...(open && control ? [[{ text: MENU.model }, { text: MENU.mode }]] : []),
], hint);
