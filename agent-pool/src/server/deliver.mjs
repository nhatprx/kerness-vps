// Takes a message from Telegram to its chat: into the editor it is open in (routes.mjs), or as the next turn of a
// run in the background (runner.mjs). One at a time for each chat, in the order they were sent: two processes in one
// chat lose messages.

import { join } from 'node:path';
import { createBackgroundRuns } from './background-runs.mjs';
import { DOOR } from './editor-door.mjs';
import { createOpenChats } from './open-chats.mjs';
import { createOpenElsewhere } from './open-elsewhere.mjs';
import { createRoutes } from './routes.mjs';
import { createEntering } from './telegram-entering.mjs';
import { createReopen } from './reopen-chat.mjs';
import { createTabs } from './telegram-tabs.mjs';
import { createUnsent } from './telegram-unsent.mjs';
import { createWaiting } from './telegram-waiting.mjs';
import { joined } from './telegram.mjs';

const MOVED_MS = 400;          // Claude Code writes down what was said a moment after saying it
const ENDED_MS = 2000;         // by then the answer of a turn that is over is in the transcript too
const RUN_ENDS_MS = 40_000, RUN_STOPS_MS = 10_000;
const OFF = 'writing to agents is off. Open Agent Pool again to turn it on.', STOPPED = 'it was stopped before the agent had it.';

/**
 * @param dataDir    where the socket and the settings of runs are kept
 * @param chats      createChats()
 * @param telegram   createTelegram(), used only once a message or an event comes
 * @param proxyPort  async () => the proxy's port, null while it is off
 * @param wrapTaken  () => names of the editors with a process wrapper of the user's own
 * @param helper     createEditorHelper()
 * @param reaches    () => whether chats in the other connected editors can be written to
 */
export function createDeliver({ dataDir, chats, telegram, proxyPort, wrapTaken, reaches = () => true, helper = null }) {
  const sock = join(dataDir, DOOR);
  const lines = new Map();     // chat id -> the last thing to do in it
  const notice = (...told) => telegram.notice(...told), chatOf = id => chats.get(id) || { id };
  const waiting = createWaiting(), unsent = createUnsent({ dataDir, notice });
  const entering = createEntering({ withdraw: id => routes.withdraw(STOPPED, id) });
  let movedAt = null, era = 0, quitting = false;

  const runs = createBackgroundRuns({ dataDir, telegram }), { runner } = runs;
  const scan = () => telegram.linked ? chats.scan().catch(() => {}) : Promise.resolve();
  // A look that is under way may have begun before the last words were written.
  const scanAfresh = () => scan().then(scan);
  const routes = createRoutes({
    sock, words: (...piece) => telegram.words(...piece),
    // Something was said in an open chat: looked at soon, not at the next round.
    moved() {
      movedAt ??= setTimeout(() => {
        movedAt = null;
        scan();
      }, MOVED_MS);
    },
    // A turn can end without an answer or a word about it.
    ended(id, again) {
      const at = Date.now();
      setTimeout(() => scanAfresh().then(() => telegram.turnOver(id, at, again())), ENDED_MS).unref();
    },
    // What it still said or read is in the transcript: looked at before anything is concluded.
    closed(id) {
      const at = Date.now();
      scanAfresh().then(() => { if (telegram.editorClosed(id, at)) unsent.closed(chatOf(id)); });
    },
    // Opening a chat in the editor ends what runs in it in the background, once that is done or after a while.
    async before(id) {
      if (await runner.ends(id, RUN_ENDS_MS)) return;
      runner.cancel(id);
      await runner.ends(id, RUN_STOPS_MS);
    },
  });
  const openChats = createOpenChats({ dataDir });
  const elsewhere = createOpenElsewhere({ chats, telegram, openChats, reachable: () => reaches() && !wrapTaken().length });
  const reopen = createReopen({ dataDir, helper, openChats, chats });
  const tabs = createTabs({ routes, openChats, waiting, reopen, notice, ready: chat => sendKept(chat) });

  /** Does things in a chat one after the other. `run` gets the way of its `n` messages. Rejects as `run` does. */
  function inLine(id, n, run) {
    const started = era, way = waiting.setOut(id, n);
    // Whether it goes no further. Looked at after every wait.
    way.over = () => {
      if (quitting || way.dropped) return true;
      if (started !== era || !telegram.options.control) throw new Error(OFF);
      return false;
    };
    const before = (lines.get(id) || Promise.resolve()).then(() => routes.found(id));
    const mine = before.then(() => way.over() ? null : run(way)).finally(way.arrived);
    const settled = mine.catch(() => {}).then(() => { if (lines.get(id) === settled) lines.delete(id); });
    lines.set(id, settled);
    return mine;
  }

  async function intoEditor(chat, msg, way) {
    const going = entering.begin(chat.id, way.n);
    way.arrived();
    const undo = telegram.sending(chat.id, msg);
    let busy, turns;
    try {
      ({ busy, turns } = await routes.send(chat.id, msg));
      if (busy && turns) telegram.queued(chat.id);       // otherwise nothing would say when its turn comes
      going.end(0);
      if (quitting) unsent.quit(chat, -going.n);
    } catch (e) {
      undo();
      if (going.end(going.n) || quitting) return;       // told, or noted
      throw e;
    }
    telegram.notice(chat, busy ? 'Sent. The agent is at work and reads it at its next step.' : 'Working on it.', chat.id);
  }

  function later(chat, msg, way) {
    way.arrived();
    waiting.keep(chat.id, msg);
    telegram.notice(chat, 'It is still working. This is sent as soon as it has answered.');
  }
  function onceReopened(chat, msg, way) {
    way.arrived();
    tabs.keep(chat, msg);
  }
  /** What was kept for a chat goes there now. @param after Promise: waited for first */
  function sendKept(chat, after = null) {
    if (!waiting.has(chat.id)) return;
    inLine(chat.id, 0, async way => {
      await after;
      if (way.over()) return;
      const next = waiting.take(chat.id, way);      // only now: they may have been dropped meanwhile
      if (next.length) await pass(chat, joined(next), 'closed', way);
    }).catch(e => telegram.notice(chat, `Not sent: ${e.message}`));
  }

  function ended(chat, { error, cancelled }) {
    const at = Date.now();
    if (error) telegram.notice(chat, error);
    else if (cancelled) telegram.notice(chat, 'Stopped.');
    telegram.runOver(chat.id, at);         // at once; that its answer is waited for ends only when it was read
    // The answer goes out before the next turn begins.
    const answered = scanAfresh().then(() => telegram.runEnded(chat.id, at));
    sendKept(chat, answered);
  }

  /** @param sure true: the user wants it closed where it is open. 'closed': it was seen to be closed, or was in our own run. */
  async function pass(chat, msg, sure, way) {
    if (chat.remote) throw new Error('that chat runs on another device, so it can only be read here.');
    const src = chats.source(chat.id);
    if (!src) throw new Error('its transcript is no longer on this computer.');
    if (src.kind !== 'claude') throw new Error('Codex chats can only be read here. Claude Code chats take messages.');
    if (tabs.has(chat.id) && waiting.has(chat.id)) return onceReopened(chat, msg, way);      // in the order they were sent
    if (routes.has(chat.id)) return intoEditor(chat, waiting.before(chat.id, msg, way), way);
    if (runner.busy(chat.id)) return later(chat, msg, way);
    const port = await proxyPort();
    if (!port) throw new Error('the proxy is off.');
    const state = await openChats.state(chat.id);
    if (sure !== true && await elsewhere.fromBefore(chat, state)) return way.over() ? undefined : onceReopened(chat, msg, way);
    if (elsewhere.asks(state, sure, src.oneOff)) return elsewhere.ask(chat, msg, state, way.over);
    if (state === 'open') await elsewhere.close(chat.id, way.over);
    // Looked at again, with nothing in between: it may have been opened, or turned off or dropped, while this waited.
    if (way.over()) return;
    if (routes.has(chat.id)) return intoEditor(chat, msg, way);
    if (runner.busy(chat.id)) return later(chat, msg, way);
    way.arrived();
    runs.start(chat, msg, { cwd: src.cwd, proxyPort: port, onEnd: how => ended(chat, how) });
    telegram.notice(chat, `Working on it.${state !== 'closed' && !src.oneOff ? elsewhere.howBack(chat) : ''}`, chat.id);
  }

  return {
    /**
     * A message from Telegram. A chat that is open in an editor gets it there, as if typed, also while it is at work.
     * One that is open nowhere goes on in the background. One that is open where it cannot be reached (a terminal) is
     * closed there first, when the user says so (`sure`) and never while it is at work. Rejects with what to tell them.
     */
    async sendToAgent(chat, msg, sure = false) {
      if (!telegram.options.control) throw new Error(OFF);
      if (quitting) return unsent.quit(chat, 1);
      return inLine(chat.id, 1, way => pass(chat, msg, sure, way));
    },
    cancelRun: id => !!id && (runner.cancel(id) || routes.interrupt(id)),
    /** Forgets the messages for this chat that no agent has yet, also in the editor's program. Resolves with how many. */
    takeBack: async id => waiting.drop(id) + await entering.takeBack(id),
    // Writing was turned off, or the bot disconnected: what runs is stopped, what waits is dropped, and the user told.
    // With `quit` the app is about to end: nothing starts any more, and the user is told at the next start.
    stop({ quit = false } = {}) {
      if (quitting) return;
      quitting = quit;
      era++;
      for (const id of waiting.chats()) {
        const n = quit ? waiting.drop(id) : waiting.dropKept(id);
        if (n) (quit ? unsent.quit : unsent.off)(chatOf(id), n);
      }
      entering.each((id, n) => {
        if (quit) unsent.quit(chatOf(id), n);
        else if (n > 1) entering.takeBack(id).then(lost => { if (lost) unsent.off(chatOf(id), lost); });
      });
      reopen.stop();
      routes.withdraw(OFF);
      runner.close();
    },
    /** At the start: what was not sent when the app quit the last time. */
    tellUnsent: unsent.tell,
    routes, runner, openChats, sock,
  };
}
