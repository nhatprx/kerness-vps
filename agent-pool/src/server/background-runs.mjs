// Messages from Telegram to a chat that is open nowhere: each is the next turn of a run in the background (runner.mjs),
// which goes through the proxy and is set as the chat is in Telegram. The accounts are in the pool, so it also runs on a
// computer that is signed out of Claude (editor-sign-in.mjs).

import { writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { settleRun } from './editor-sign-in.mjs';
import { createRunner } from './runner.mjs';

/** @param telegram createTelegram(), used only once a run starts */
export function createBackgroundRuns({ dataDir, telegram }) {
  const SETTINGS = join(dataDir, 'telegram-run.json');
  let port = null;             // the proxy's

  const runner = createRunner({
    variables: settleRun,
    settings() {
      writeFileSync(SETTINGS, JSON.stringify({ env: { ANTHROPIC_BASE_URL: `http://localhost:${port}` } }), { mode: 0o600 });
      return SETTINGS;
    },
  });
  return {
    runner,
    /** @param onEnd ({ error, cancelled }) */
    start(chat, msg, { cwd, proxyPort, onEnd }) {
      port = proxyPort;
      const undo = telegram.sending(chat.id, null);
      try {
        runner.run({
          session: chat.id, cwd, text: msg.text, images: msg.images,
          model: telegram.modelOf(chat.id), effort: telegram.effortOf(chat.id), mode: telegram.modeOf(chat.id), onEnd,
          onWords: (words, fresh) => telegram.words(chat.id, words, fresh),
        });
      } catch (e) {
        undo();
        throw e;
      }
    },
  };
}
