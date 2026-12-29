// The pool in Telegram: the app with thirty made-up accounts, and a Bot API that has the limits of the real one,
// refuses an edit that changes nothing, and fails when told to (`w.fault`).

import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { closeSync, openSync, readFileSync, writeFileSync } from 'node:fs';
import { createServer } from 'node:http';
import { join } from 'node:path';
import { isolatedEnv, startApp } from './app-server.mjs';
import { listen, stopAll, throwawayFolder } from './cleanup.mjs';
import { silentUpstream } from './fake-api.mjs';
import { OWNER, TOKEN } from './fake-telegram.mjs';
import { sleep, until } from './wait.mjs';

export const LONG = `${'very-long-name-'.repeat(8)}@example.com`, ODD = '*bold* <b>[x](y)</b> `code`\nline 2';
export const keyOf = n => createHash('sha256').update(`id:ID-SECRET-${n}`).digest('hex').slice(0, 12);

function refusal(b) {
  const all = (b.reply_markup?.inline_keyboard || []).flat();
  if (!b.text || b.text.length > 4096) return 'message is too long';
  if (all.length > 100) return 'too many buttons';
  return all.some(x => !x.text || Buffer.byteLength(x.callback_data) > 64) ? 'BUTTON_DATA_INVALID' : null;
}
function edit(w, b) {
  const m = w.messages.get(b.message_id), next = JSON.stringify([b.text, b.reply_markup]);
  if (!m) return 'message to edit not found';
  m.tries++;
  if (m.last === next) return 'message is not modified';
  Object.assign(m, b, { last: next, edits: m.edits + 1 });
  return null;
}
const METHODS = {
  getMe: () => ({ username: 'pool_bot' }), getWebhookInfo: () => ({ url: '' }), getMyName: () => ({ name: 'Pool' }),
  async getUpdates(w) {
    for (let i = 0; i < 20 && !w.updates.length; i++) await sleep(25);
    return w.updates.splice(0);
  },
  sendMessage(w, b) {
    const id = w.nextMessage++;
    w.messages.set(id, { ...b, id, edits: 0, tries: 0, last: JSON.stringify([b.text, b.reply_markup]) });
    return { message_id: id };
  },
};
async function answer(w, method, b) {
  w.sent.push({ method, b });
  const fault = w.fault?.(method, b);
  if (fault) return { ok: false, ...fault };
  const no = /^(send|edit)Message/.test(method) && (refusal(b) || (method === 'editMessageText' && edit(w, b)))
    || (method === 'answerCallbackQuery' && b.callback_query_id === 'old' && 'query is too old');
  if (no) return { ok: false, error_code: 400, description: `Bad Request: ${no}` };
  return { ok: true, result: await METHODS[method]?.(w, b) ?? true };
}

/** What the user does in Telegram. */
function userActions(w) {
  let update = 1;
  const push = entry => w.updates.push({ update_id: update++, ...entry });
  w.say = (text, x = {}) => push({ message: {
    chat: { id: OWNER, type: 'private' }, from: { username: 'me' }, text, date: Math.floor(Date.now() / 1000), ...x,
  } });
  w.press = (data, id, x = {}) => push({ callback_query: { id: 'new', data, message: { message_id: id, chat: { id: OWNER } }, ...x } });
  w.button = (m, label) => m.reply_markup.inline_keyboard.flat().find(b => label.test(b.text));
  /** Sends a command and gives the message that answers it. */
  w.ask = async (text, title) => {
    const from = w.nextMessage;
    w.say(text);
    return w.until(text, () => [...w.messages.values()].find(m => m.id >= from && title.test(m.text)));
  };
  /** Presses what a button carries, and waits until the message was edited (or was right already). */
  w.pressed = async (m, data, x) => {
    const { tries } = m;
    w.press(data, m.id, x);
    await w.until(data, () => m.tries > tries);
    return m;
  };
  w.tap = (m, label) => {
    const b = w.button(m, label);
    assert(b, `no button ${label} in:\n${m.text}\n${JSON.stringify(m.reply_markup)}`);
    return w.pressed(m, b.callback_data);
  };
}

function accounts(upstream, special) {
  return Array.from({ length: 30 }, (_, i) => {
    const n = i + 1, name = n > 10 ? `${n}-${LONG}` : `user-${n}@example.com`;
    return { id: `ID-SECRET-${n}`, name, type: 'oauth', accessToken: `TOKEN-SECRET-${n}`, refreshToken: `TOKEN-SECRET-R${n}`,
      expiresAt: Date.now() + 9e8, priority: n, upstream, ...special[n] };
  });
}
function storedState(w, file) {
  w.config = () => JSON.parse(readFileSync(file, 'utf8'));
  w.write = config => writeFileSync(file, JSON.stringify(config));
  w.stored = n => w.config().accounts.find(a => a.id === `ID-SECRET-${n}`);
  w.order = () => w.config().accounts.map((a, i) => [a.priority ?? 0, i, a.id]).sort((a, b) => a[0] - b[0] || a[1] - b[1])
    .map(x => Number(x[2].split('-').pop()));
}

/** `special` changes accounts by their number, from 1. The bot is linked; `control` lets it change things. */
export async function poolWorld({ special = {}, control = true } = {}) {
  const w = { messages: new Map(), sent: [], updates: [], nextMessage: 100, fault: null };
  const last = () => [...w.messages.values()].slice(-3).map(m => `${m.id} ${m.text}`).join('\n---\n');
  w.until = (what, check, ms = 20_000) => until(what, check, ms, last);
  userActions(w);
  const bot = await listen(createServer((req, res) => {
    let raw = '';
    req.on('data', d => { raw += d; });
    req.on('end', async () => res.end(JSON.stringify(await answer(w, req.url.split('/').pop(), JSON.parse(raw || '{}')))));
  }));
  const upstream = await silentUpstream(), dir = throwawayFolder(), said = join(dir, 'app.log'), log = openSync(said, 'a');
  w.data = join(dir, 'data');
  storedState(w, join(w.data, 'agent-pool.json'));
  const config = { proxy: { apiKey: 'KEY-SECRET-proxy' }, upstream: upstream.url, accounts: accounts(upstream.url, special) };
  const app = await startApp({ data: w.data, env: isolatedEnv(dir), config, telegram: bot.url, log });
  Object.assign(w, { app, api: app.api });
  const { link } = await app.api('/api/telegram/connect', { token: TOKEN });
  w.say(`/start ${link.split('=')[1]}`);
  await w.until('linked', () => [...w.messages.values()].some(m => /^Linked/.test(m.text)));
  if (!control) await app.api('/api/telegram/options', { control });
  /** Everything this file had the bot send, and all the app wrote down. */
  w.nothingSecret = () => {
    const all = w.sent.filter(x => /Message/.test(x.method)).map(x => JSON.stringify(x.b)).join('\n');
    assert.doesNotMatch(all, /SECRET|AAAAAAAA|127\.0\.0\.1|localhost|app-settings|\p{Extended_Pictographic}/u);
    assert(!all.includes(dir), 'no folder of this computer');
    assert.doesNotMatch(readFileSync(said, 'utf8'), /SECRET|AAAAAAAA/);
  };
  w.close = async () => {
    await app.close();
    await stopAll();
    bot.close();
    upstream.close();
    closeSync(log);
  };
  return w;
}
