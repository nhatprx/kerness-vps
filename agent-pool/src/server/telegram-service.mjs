// Telegram, the pool's chats in the user's own bot: makes its parts and joins them. They call each other, so
// each looks the others up when it is called; nothing calls before all of them are made.

import { join } from 'node:path';
import { createAgentPrompts } from './agent-prompts.mjs';
import { createChats } from './chats.mjs';
import { createDeliver } from './deliver.mjs';
import { demoChats } from './demo.mjs';
import { createEditorHelper } from './editor-helper.mjs';
import { PROGRAM } from './editor-program.mjs';
import { DATA_DIR, DEMO } from './environment.mjs';
import { listed } from './open-sessions.mjs';
import { configuredPort } from './pool-config.mjs';
import { poolSessions, poolSessionsForSure } from './pool-sessions.mjs';
import { portOpen } from './proxy-status.mjs';
import { createTap } from './tap.mjs';
import { createTelegramHook } from './telegram-hook.mjs';
import { createTelegram } from './telegram.mjs';
import { createWindowRest } from './window-rest.mjs';
import { createWindowSwitch } from './window-switch.mjs';

const SCAN_MS = 3000;
const CLAUDE_MODELS = ['Default', 'Opus', 'Sonnet', 'Haiku'].map(name => ({ value: name.toLowerCase(), name }));

/**
 * @param overview what the app's own page shows, for the bot's quota commands
 * @param pool gives what createPoolActions() returns, for the bot's pool commands
 */
export function createTelegramService({ ide, overview, pool }) {
  // The chats of the user's other devices (see tap.mjs).
  const tap = createTap({ wanted: () => telegram.linked, onAnswer: (chat, a) => telegram.answer(chat, a) });
  const chats = createChats({
    getSessions: async () => [...await poolSessions(), ...deliver.routes.sessions()],
    onUser: (chat, u) => telegram.said(chat, u),
    onAnswer: (chat, a) => telegram.answer(chat, a),
    onStep: (chat, s) => telegram.step(chat, s),
    onResult: (id, call) => telegram.prompts.settle(id, call.tool, call.input),
  });
  const telegram = createTelegram({
    dataDir: DATA_DIR, demo: DEMO, overview,
    getChats: DEMO ? demoChats : () => [...chats.list(), ...tap.list()].sort((a, b) => b.lastSeen - a.lastSeen),
    conversation: async id => tap.conversation(id) ?? chats.conversation(id),
    getChat: id => (DEMO ? demoChats() : tap.list()).find(c => c.id === id) ?? chats.get(id),
    recall: id => chats.recall(id),
    // The models of a chat, and changing it: in the open chat itself, or for its next run in the background.
    models(chat) {
      if (chat.remote || chat.agent !== 'Claude') throw new Error('The model can only be changed in Claude Code chats on this computer.');
      const { models, model } = deliver.routes.models(chat.id);
      return { models: models || CLAUDE_MODELS, model, open: deliver.routes.has(chat.id) };
    },
    setModel: (chat, value) => deliver.routes.setModel(chat.id, value),
    state: (chat, change) => deliver.routes.state(chat.id, change),
    folder: chat => chats.source(chat.id)?.cwd || null,
    pool,
    sendToAgent: (chat, msg, sure) => deliver.sendToAgent(chat, msg, sure),
    cancelRun: id => deliver.cancelRun(id),
    onLinked: () => hook.sync(),
    dropWaiting: id => deliver.takeBack(id),
  });
  const helper = createEditorHelper({ dataDir: DATA_DIR, program: join(DATA_DIR, PROGRAM) });
  // Also without Telegram, when nobody looks at the chats: it has its own, which tells nobody anything.
  const quiet = createChats({ getSessions: poolSessionsForSure, onAnswer() {} });
  const windows = createWindowSwitch({ helper, rest: createWindowRest({ openChats: { listed }, chats: quiet, looks: false }) });
  const deliver = createDeliver({
    dataDir: DATA_DIR, chats, telegram, helper, wrapTaken: () => hook.wrapTaken(), reaches: () => hook.reachesEditors(),
    async proxyPort() {
      const port = await configuredPort();
      return port && await portOpen(port) ? port : null;
    },
  });
  const hook = createTelegramHook({ telegram, ide, deliver, helper, onAsk: createAgentPrompts({ chats, telegram, deliver }) });
  setInterval(() => { if (telegram.linked) chats.scan().catch(() => {}); }, SCAN_MS).unref();

  return {
    telegram, chats, tap, hook, deliver, windows,
    close() {
      telegram.close();
      windows.stop();
      deliver.stop({ quit: true });
      hook.close();
    },
  };
}
