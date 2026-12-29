// The bot linked to a fake Bot API that keeps the messages of the window, and refuses old ones the way the real one does.
// `fake`, `tg` and `agent` are new for each test.
import assert from 'node:assert/strict';
import { mkdtempSync, rmSync } from 'node:fs';
import { createServer } from 'node:http';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { after, afterEach, beforeEach } from 'node:test';

const TOKEN = `123456789:${'A'.repeat(35)}`, USER = 42;
export const DAY = 86400;
export const CHAT = { id: '11111111-1111-4111-8111-111111111111', agent: 'Claude', project: 'shop', title: 'Fix login', where: 'IDE' };
export const sleep = ms => new Promise(r => setTimeout(r, ms));
export const seconds = () => Math.floor(Date.now() / 1000);
export async function until(what, fn, ms = 12_000) {
  for (const t = Date.now(); Date.now() - t < ms; await sleep(20)) {
    const v = await fn();
    if (v) return v;
  }
  throw new Error(`timeout: ${what}`);
}

// ── the fake ──
export let fake, tg, toAgent, agent;
let dir;
const fresh = () => ({ messages: new Map(), last: 0, updates: [], update: 1, calls: [], trouble: () => null });
export const add = (text, extra = {}) => {
  const id = ++fake.last;
  fake.messages.set(id, { id, text, date: seconds(), ...extra });
  return id;
};
export const refuse = (code, description, parameters) => ({ ok: false, error_code: code, description, parameters });
const METHODS = {
  getMe: () => ({ username: 'pool_bot' }),
  getMyName: () => ({ name: 'Pool' }),
  getWebhookInfo: () => ({ url: '' }),
  // Kept until the next offset confirms them, as Telegram does.
  async getUpdates({ offset = 0 }) {
    const f = fake;
    f.updates = f.updates.filter(u => u.update_id >= offset);
    for (let i = 0; i < 20 && !f.updates.length; i++) await sleep(10);
    return f.updates;
  },
  sendMessage: b => ({ message_id: add(b.text, { markup: b.reply_markup }) }),
  editMessageText(b) {
    const m = fake.messages.get(b.message_id);
    if (!m) return refuse(400, 'Bad Request: message to edit not found');
    Object.assign(m, { text: b.text, markup: b.reply_markup });
    return true;
  },
  deleteMessages(b) {
    assert.equal(b.chat_id, USER);
    assert(b.message_ids.length >= 1 && b.message_ids.length <= 100, 'at most 100 ids a call');
    const found = b.message_ids.map(id => fake.messages.get(id)).filter(Boolean);
    if (found.some(m => seconds() - m.date > 2 * DAY)) return refuse(400, "Bad Request: message can't be deleted for everyone");
    found.forEach(m => fake.messages.delete(m.id));
    return true;
  },
};
const server = createServer((req, res) => {
  let body = '';
  req.on('data', d => { body += d; });
  req.on('end', async () => {
    const method = req.url.split('/').pop(), b = JSON.parse(body || '{}');
    const trouble = fake.trouble(method, b);
    fake.calls.push({ method, b });
    if (trouble === 'down') return req.socket.destroy();
    const got = trouble || await (METHODS[method] || (() => true))(b);
    res.end(JSON.stringify(got.ok === false ? got : { ok: true, result: got }));
  });
});
await new Promise(r => { server.listen(0, '127.0.0.1', r); });
server.unref();
process.env.AP_TELEGRAM_API = `http://127.0.0.1:${server.address().port}`;
const { createTelegram } = await import('../../src/server/telegram.mjs');

const make = () => createTelegram({
  dataDir: dir, getChats: () => [CHAT], getChat: id => id === CHAT.id ? { ...CHAT, active: true } : null,
  conversation: async () => agent.talk ? agent.talk() : { turns: agent.turns, steps: [] },
  sendToAgent: async (chat, msg) => { toAgent.push(msg.text); },
  dropWaiting: () => agent.waiting.splice(0).length,
  cancelRun: async id => { agent.cancelled.push(id); return agent.open; },
  models: () => ({ models: [], open: false }), setModel: async () => {}, state: async () => ({}),
});
export const write = (text, extra = {}, from = USER) => {
  const id = from === USER ? add(text) : 1;
  const message = { message_id: id, date: seconds(), chat: { id: from, type: 'private' }, text, ...extra };
  fake.updates.push({ update_id: fake.update++, message });
  return id;
};
export const tap = (id, data) => {
  const message = { message_id: id, chat: { id: USER } };
  fake.updates.push({ update_id: fake.update++, callback_query: { id: 'q', data, message } });
};
export const shown = () => [...fake.messages.values()];
export const find = pattern => shown().find(m => pattern.test(m.text));
export const deletions = () => fake.calls.filter(c => c.method === 'deleteMessages');
export const fill = (n, extra) => Array.from({ length: n }, () => add('filler', extra));
export const clear = async (pattern = /^This window was/) => {
  write('/clear');
  return until('the note', () => find(pattern));
};

beforeEach(async () => {
  dir = mkdtempSync(join(tmpdir(), 'agent-pool-clear-'));
  fake = fresh(); toAgent = [];
  agent = { turns: [], open: true, cancelled: [], waiting: [], talk: null };
  tg = make();
  const { link } = await tg.connect(TOKEN).then(() => tg.view());
  write(`/start ${link.split('=')[1]}`);
  await until('the link', () => find(/^Linked/));
});
afterEach(async () => {
  tg.close();
  await tg.disconnect();
  rmSync(dir, { recursive: true, force: true });
});
after(() => {
  server.close();
  server.closeAllConnections();
});

/** The app is closed and started again. */
export async function restart() {
  tg.close();
  tg = make();
  await tg.init();
}
export async function openButton() {
  write('/chats');
  return (await until('the list', () => find(/^Tap a chat/))).markup.inline_keyboard[0][0].callback_data;
}
/** Picks the chat, with writing to agents allowed. */
export async function openChat() {
  await tg.setOptions({ control: true });
  tap(1, await openButton());
  await until('the chat to open', () => find(/Everything you type goes there/));
}
/** Sends it, and waits for a message like this in return. */
export async function say(text, pattern) {
  const from = fake.last;
  write(text);
  return until(String(pattern), () => shown().find(m => m.id > from + 1 && pattern.test(m.text)));
}
