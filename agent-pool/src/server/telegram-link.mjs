// The link to the user's bot: what is kept about it in data/telegram.json (owner-only), and calls of the Bot API.

import { AsyncLocalStorage } from 'node:async_hooks';
import { readFile, rename, rm, writeFile } from 'node:fs/promises';
import { join } from 'node:path';
import { HOSTED } from './environment.mjs';
import { wholeText } from './telegram-text.mjs';

/** The topic of the message or tap that is being answered: what is sent meanwhile without a topic of its own goes there. */
export const within = new AsyncLocalStorage();

// send: whether answers are sent at all. all: from every chat but the muted; otherwise from those in
// follow, session id -> when it was turned on.
// ownName: what the bot was called before it took the name of a chat; name: what it is called now.
// prompts, control: answering an agent's prompts and writing to agents from Telegram. On whenever the app starts with a bot.
// VPS Control: both are off on a server, for good: the agents are on other devices.
// topicMode: whether each chat has a topic. topics: chat id -> { thread, name }. pinned: the message with the quota.
// current: the chat that what is typed goes to. offset: the next update to take from Telegram.
const EMPTY = {
  token: null, bot: null, chatId: null, chatName: null, send: true, all: true, follow: {}, mute: [], alerts: true, prompts: !HOSTED,
  control: !HOSTED, current: null, offset: null, keys: false, ownName: null, name: null, models: {}, efforts: {}, modes: {},
  topicMode: false, topics: {}, pinned: null,
};

export function createLink({ dataDir, api }) {
  const file = join(dataDir, 'telegram.json');
  let saving = Promise.resolve();
  const link = {
    cfg: { ...EMPTY },
    code: null,                     // links the chat that sends it
    wasOff: false,                  // the user had not turned both on, in a version that let them choose
    error: null,                    // shown in the app
    activeSince: Date.now(),        // answers from before the app started or the bot was linked are not sent
    async save(patch) {
      link.cfg = { ...link.cfg, ...patch };
      const run = saving.then(write);
      saving = run.catch(() => {});
      return run;
    },
    /** False when there is nothing to go on with. */
    async load() {
      try {
        const saved = JSON.parse(await readFile(file, 'utf8'));
        // Before 0.2.4 there was no `send`, and nothing was followed until chosen: leave it so.
        const send = saved.send ?? !!(saved.all || Object.keys(saved.follow || {}).length);
        link.cfg = { ...EMPTY, ...saved, send, prompts: !HOSTED, control: !HOSTED };
        link.wasOff = !HOSTED && !(saved.prompts && saved.control);
        return true;
      } catch { return false; }
    },
    /** Another bot, not linked to a chat yet. */
    renew: (token, bot) => link.save({ ...EMPTY, token, bot }),
    clear() { link.cfg = { ...EMPTY }; },
    async remove() {
      await saving;
      await rm(file, { force: true });
    },
    call,
    fileUrl: path => `${api}/file/bot${link.cfg.token}/${path}`,
  };

  async function write() {
    if (!link.cfg.token) return;             // disconnected meanwhile
    const tmp = `${file}.tmp`;
    await writeFile(tmp, JSON.stringify(link.cfg, null, 2) + '\n', { mode: 0o600 });
    await rename(tmp, file);
  }

  /** What goes to the user's chat goes into the topic that is being answered in, unless it names one, also null. */
  function addressed(method, body) {
    const thread = within.getStore(), form = body instanceof FormData;
    if (!/^send/.test(method) || (form ? body.has('message_thread_id') : 'message_thread_id' in body)) return body;
    if (!thread || String(form ? body.get('chat_id') : body.chat_id) !== String(link.cfg.chatId)) return body;
    if (!form) return { ...body, message_thread_id: thread };
    body.set('message_thread_id', String(thread));
    return body;
  }
  async function call(method, given = {}, { token = link.cfg.token, signal, timeout = 20_000 } = {}) {
    const body = addressed(method, given);
    const json = { headers: { 'content-type': 'application/json' }, body: body instanceof FormData ? null : JSON.stringify(body, wholeText) };
    let j;
    try {
      const r = await fetch(`${api}/bot${token}/${method}`, {
        method: 'POST', ...(body instanceof FormData ? { body } : json),
        signal: AbortSignal.any([AbortSignal.timeout(timeout), ...(signal ? [signal] : [])]),
      });
      j = await r.json();
    } catch { throw Object.assign(new Error('Could not reach Telegram.'), { code: 0 }); }   // the cause can hold the URL, so the token
    if (j.ok) return j.result;
    throw Object.assign(new Error(j.description || 'Telegram refused the request.'), {
      code: j.error_code, retryAfter: j.parameters?.retry_after,
    });
  }
  return link;
}
