// The chats as the bot shows them: their names, the list, one that is opened, and the buttons under the text field.

import { HOSTED } from './environment.mjs';
import { topicMenu, windowMenu } from './telegram-menu.mjs';
import { answerHtml, richOf } from './telegram-rich.mjs';
import { cut, inParts, keyOf, quote } from './telegram-text.mjs';
import { prose } from './words.mjs';

const PAGE = 3;                           // turns shown of a chat at a time
const AT_WORK_MS = 10 * 60_000;
// VPS Control: on a server it cannot be turned on.
export const OFF = HOSTED ? 'Agents cannot be written to from here: they run on your other devices.'
  : 'Writing to agents is off. Open Agent Pool again to turn it on.';
const HOW_TOPICS = 'Each chat gets a topic of its own once its agent answers. What you type there goes to its agent. '
  + 'To write to another chat, type here and choose it.';
const clock = at => new Date(at).toLocaleString([], { weekday: 'short', hour: '2-digit', minute: '2-digit', hour12: false });

export const label = c => [c.project, c.title].filter(Boolean).join(' · ') || c.id.split('/').pop().slice(0, 8);
export const plainLabel = c => label(c).replace(/[*`\n]/g, '');
const heading = c => `**${plainLabel(c)}**\n${[c.agent, c.where].filter(Boolean).join(' · ')}`;

/** @param t the parts of the bot (telegram.mjs) */
export function createChatViews(t) {
  const { link, sent, getChat, getChats, conversation } = t;
  const canWrite = c => link.cfg.control && !c.remote && c.agent === 'Claude';
  /** The chat that what is typed goes to: that of the topic it is typed in, or the one that is open. */
  const currentId = () => (t.topics.on() ? t.topics.here() : link.cfg.current);
  const current = () => currentId() && getChat(currentId());

  /** The chat that is written to may be forgotten, after a night or a start of the app. It is still where it was. */
  async function recall() {
    const id = currentId();
    if (id && !getChats().some(c => c.id === id)) await t.recall(id).catch(e => console.error(`A chat to find again: ${e.message}`));
  }

  /** Shown in the empty text field: where typing goes. */
  function placeholder() {
    const c = link.cfg.control && current();
    return c && canWrite(c) ? `To: ${label(c)}`.slice(0, 64) : '';
  }
  /** The buttons under the text field; sent again when what they say changes. */
  const menu = chat => (t.topics.on() ? topicMenu(link.cfg.control, chat)
    : windowMenu(link.cfg.control, !!link.cfg.current, placeholder()));

  /** Where the user is writing to, as a line. */
  function writingTo(c) {
    if (canWrite(c)) {
      return `You are in **${plainLabel(c)}**. Everything you type goes there until you pick another in Chats or tap Exit chat.`;
    }
    if (c.remote) return 'This chat runs on another device, so it can only be read here.';
    return c.agent !== 'Claude' ? 'Codex chats can only be read here.' : OFF;
  }
  const sendingText = () => (link.cfg.send ? '' : 'Answers are not sent here now. Turn that on in Agent Pool: Settings → Telegram.\n\n');
  function list() {
    const chats = getChats().slice(0, 30);
    const about = c => [c.agent, c.where, c.id === link.cfg.current ? 'open here' : ''].filter(Boolean).join(', ');
    const button = c => ({ text: `${label(c).slice(0, 80)} (${about(c)})`, callback_data: `o:${keyOf(c.id)}` });
    return {
      text: `${sendingText()}${chats.length ? 'Tap a chat to open it.' : 'No chats are running in the pool right now.'}`,
      reply_markup: { inline_keyboard: chats.map(c => [button(c)]) },
    };
  }

  function unanswered(c, talk) {
    const last = c.active && talk?.turns.at(-1);
    return !!last && !last.answer && !last.stopped && !sent.isOver(c.id, last.at);
  }
  const seenAtWork = id => Date.now() - sent.atWork.get(id) < AT_WORK_MS;

  async function pick(id) {
    if (t.topics.on()) return;           // each has a topic: none is the open one
    await link.save({ current: id });
    t.name.take();
  }
  function showTurn(c, turn, newest) {
    if (turn.user) t.out.push(`**You** · ${clock(turn.at)}\n${quote(cut(prose(turn.user), 1000))}`, {}, c.id);
    if (!turn.answer) return;
    const text = prose(turn.answer);
    inParts(newest ? text : cut(text, 1500)).forEach((p, k) => t.out.push(k ? p : `**${c.agent}**\n${p}`, {}, c.id));
  }
  function statusOf(c, talk, page, skip) {
    if (!page.length) return 'Nothing has been said here yet.';
    if (skip) return 'Earlier messages of this chat.';
    // Without an answer to the last message the agent is still at it.
    if (!unanswered(c, talk)) return page.at(-1).stopped ? 'The last turn was stopped.' : 'This is the latest.';
    return ['Working…', ...talk.steps.map(x => '• ' + x.replace(/[*`]/g, '').slice(0, 160))].join('\n');
  }
  /** With topics: the last turn, in the topic of the chat. */
  async function openTopic(c) {
    const talk = await conversation(c.id), last = talk?.turns.at(-1);
    const asked = last?.user ? `**You**\n\n${quote(cut(prose(last.user), 1000))}` : '';
    const answer = last?.answer ? prose(last.answer) : '', state = statusOf(c, talk, last ? [last] : [], 0);
    const html = `${richOf(asked)}${answer ? answerHtml(answer) : richOf(state)}`;
    t.out.push([asked, answer || state].filter(Boolean).join('\n\n'), { html }, c.id);
  }
  /** Shows a chat as it stands: its last turns, the newest answer in full, and what the agent is doing. */
  async function open(c, skip = 0) {
    if (t.topics.on()) return openTopic(c);
    if (!skip) await pick(c.id);     // also one that can only be read: typing must not go to the chat before it
    const talk = await conversation(c.id) || { turns: [], steps: [] };
    const end = talk.turns.length - skip, page = talk.turns.slice(Math.max(0, end - PAGE), Math.max(0, end));
    t.out.push(`${heading(c)}${skip ? ' · earlier' : ''}`, {}, c.id);
    page.forEach((turn, i) => showTurn(c, turn, !skip && i === page.length - 1));
    const status = statusOf(c, talk, page, skip);
    const older = talk.turns.length > skip + PAGE && [[{ text: 'Earlier', callback_data: `e:${keyOf(c.id)}:${skip + PAGE}` }]];
    t.out.push(skip ? status : `${status}\n\n${writingTo(c)}`, older ? { reply_markup: { inline_keyboard: older } } : {}, c.id);
  }

  /** The name of its chat, if a text starts with it. */
  function nameIn(text, c) {
    return c && [heading(c), `**${plainLabel(c)} (${c.agent})**`, `**${plainLabel(c)}**`].find(n => text.startsWith(`${n}\n`));
  }
  /** How a text about a chat reads: without its name in its own topic, and never without it anywhere else. */
  function reads(text, id, own) {
    const c = getChat(id), name = nameIn(text, c);
    if (own) return name ? text.slice(name.length).trimStart() : text;
    return c && !name ? `${heading(c)}\n\n${text}` : text;
  }

  return {
    reads, recall, currentId, plainLabel, heading, canWrite, current, menu, writingTo, list, open, pick, seenAtWork, sendingText,
    byKey: key => getChats().find(c => keyOf(c.id) === key),
    isAtWork: async c => seenAtWork(c.id) || unanswered(c, await conversation(c.id)),
    /** The chat that is open here; says so when there is none to change. */
    here() {
      const chat = current();
      if (link.cfg.control && chat) return chat;
      const how = t.topics.on() ? 'Do that in the topic of a chat.' : 'Open a chat first: tap **Chats**.';
      t.out.push(link.cfg.control ? how : OFF, menu());
      return null;
    },
    howTo: () => t.topics.on() ? HOW_TOPICS : `Use the buttons below. Tap **Chats** to open one${link.cfg.control ? ', then just type to write to it' : ''}.`,
  };
}
