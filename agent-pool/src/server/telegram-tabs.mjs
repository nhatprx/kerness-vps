// Chats that are open in an editor since before messages from Telegram could get in there. Their messages are kept. Our
// extension opens the chat again (reopen-chat.mjs), or else the user does, and they go in by themselves. They also go when it is
// open nowhere any more.

const LOOK_MS = 2000;
const CLOSED_MS = 10_000;        // an editor that loads its window again has the chat closed for a moment
const LONG_MS = 5 * 60_000;
const BY_ITSELF = 'Kept for a moment. This chat was opened in the editor before Telegram was linked, so it is opened there once more, by '
  + 'itself: as soon as the agent has finished and nobody is typing in the editor. Then your message goes in. '
  + 'Text typed there and not sent is lost.';
const NOT_YET = 'Still kept: an agent (Claude or Codex), a task or a program being debugged is at work in that window, or somebody is using the editor. '
  + 'It goes in by itself after that. To send it now, reload the editor\'s window, which ends what runs there.';
const BY_HAND = 'This chat has been open in the editor since before Telegram was linked, and it could not be opened again by itself. Your '
  + 'message is kept. Reload the editor\'s window once (Command Palette: Developer: Reload Window) and it goes in. '
  + 'That can end what runs in the window, such as a notebook or a terminal. After that, messages always go straight in.';

/**
 * @param reopen createReopen() @param ready (chat): what is kept for it can go
 * @param notice (chat, text, id) tells the user, with a Stop button
 */
export function createTabs({ routes, openChats, waiting, reopen, ready, notice }) {
  const tabs = new Map();        // chat id -> { chat, since, closedAt, byHand, late, looking }
  let timer = null;

  async function openAgain(tab) {
    if (tab.byHand) return;
    const { id } = tab.chat, goes = await reopen.step(tab.chat).catch(() => reopen.over(id).then(() => false, () => false));
    const late = !tab.late && Date.now() - tab.since >= LONG_MS;
    tab.byHand = !goes;
    tab.late ||= late;
    if (waiting.has(tab.chat.id) && (late || !goes)) notice(tab.chat, goes ? NOT_YET : BY_HAND, tab.chat.id);
  }
  async function canGo(tab) {
    if (reopen.phase(tab.chat.id) === 'asked') await openAgain(tab);
    const phase = reopen.phase(tab.chat.id);
    if (phase === 'asked') return false;          // the tab it is in now may be closed
    if (routes.has(tab.chat.id)) return true;
    if (phase === 'opening') return false;
    const state = await openChats.state(tab.chat.id);
    if (state === 'unsure') tab.closedAt = null;           // it may be open: looked at again
    else if (state !== 'open') tab.closedAt ??= Date.now();
    else {
      tab.closedAt = null;
      await openAgain(tab);
    }
    return tab.closedAt !== null && Date.now() - tab.closedAt >= CLOSED_MS;
  }
  async function lookAt(id, tab) {
    const go = waiting.has(id) && await canGo(tab);
    if (waiting.has(id) && !go) return;
    tabs.delete(id);
    if (go) ready(tab.chat);          // at once, or a message sent meanwhile would overtake what is kept
    reopen.over(id).catch(() => {});
  }
  /** Each chat for itself: one that takes long does not hold up another. */
  function look() {
    for (const [id, tab] of tabs) {
      if (tab.looking) continue;
      tab.looking = true;
      lookAt(id, tab).catch(e => console.error(`A chat to open again: ${e.message}`)).finally(() => { tab.looking = false; });
    }
    if (tabs.size) return;
    clearInterval(timer);
    timer = null;
  }
  return {
    has: id => tabs.has(id),
    keep(chat, msg) {
      waiting.keep(chat.id, msg);
      const kept = tabs.has(chat.id), byHand = !reopen.possible;
      if (!kept) tabs.set(chat.id, { chat, since: Date.now(), closedAt: null, byHand, late: false, looking: false });
      notice(chat, kept ? 'Kept too. It goes in after the one before.' : byHand ? BY_HAND : BY_ITSELF, chat.id);
      timer ??= setInterval(look, LOOK_MS).unref();
    },
  };
}
