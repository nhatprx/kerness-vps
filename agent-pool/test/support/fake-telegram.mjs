// A Bot API that keeps what the bot sends and hands it what the user writes and presses.
import { createServer } from 'node:http';
import { listen } from './cleanup.mjs';
import { sleep } from './wait.mjs';

export const TOKEN = `123456789:${'A'.repeat(35)}`;
export const OWNER = 42;
export const PNG = Buffer.from(
  'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==', 'base64');

const ok = result => ({ ok: true, result });
const refused = (code, description, extra = {}) => ({ ok: false, error_code: code, description, ...extra });

function addMessage(tg, body) {
  const id = tg.nextMessage++;
  tg.messages.set(id, { id, ...body, edits: 0 });
  return ok({ message_id: id });
}

function rename(tg, body) {
  if (!tg.limit) {
    tg.name = body.name;
    return ok(true);
  }
  const retry = tg.limit;
  tg.limit = 0;
  return refused(429, 'Too Many Requests', { parameters: { retry_after: retry } });
}

const answers = {
  getMe: () => ok({ username: 'pool_bot' }),
  getWebhookInfo: () => ok({ url: '' }),
  getMyName: tg => ok({ name: tg.name }),
  setMyName: rename,
  getFile: () => ok({ file_path: 'photos/x.jpg' }),
  sendMessage: addMessage,
  sendDocument: (tg, body) => addMessage(tg, { ...body, via: 'sendDocument', reply_markup: {} }),
  sendPhoto: (tg, body) => addMessage(tg, { ...body, via: 'sendPhoto', reply_markup: {} }),
  sendChatAction: tg => {
    tg.typing++;
    return ok(true);
  },
  editMessageText: (tg, body) => {
    const message = tg.messages.get(body.message_id);
    if (message) Object.assign(message, { text: body.text, reply_markup: body.reply_markup, edits: message.edits + 1 });
    return ok({});
  },
};

async function updates(tg) {
  for (let i = 0; i < 20 && !tg.updates.length; i++) await sleep(50);
  return ok(tg.updates.splice(0));
}

async function reply(tg, req, res, raw) {
  if (req.url.startsWith('/file/')) return res.end(PNG);
  const [, token, method] = req.url.split('/');
  const upload = req.headers['content-type']?.startsWith('multipart');
  const body = upload ? { text: `FILE ${raw}` } : JSON.parse(raw || '{}');
  if (token !== `bot${TOKEN}`) return res.end(JSON.stringify(refused(401, 'Unauthorized')));
  if (method === 'getUpdates') return res.end(JSON.stringify(await updates(tg)));
  if (method === 'sendMessage' && tg.down) return req.socket.destroy();
  if (method === 'sendMessage' && tg.reject && body.parse_mode) {
    tg.reject--;
    return res.end(JSON.stringify(refused(400, "can't parse entities")));
  }
  if (!['getMe', 'getWebhookInfo'].includes(method)) tg.calls.push([method, body]);
  res.end(JSON.stringify(answers[method]?.(tg, body) ?? ok(true)));
}

/** What the user does in their private chat with the bot. */
function userActions(tg) {
  let update = 1;
  const push = entry => tg.updates.push({ update_id: update++, ...entry });
  tg.say = (text, to, extra = {}, chat = OWNER) => push({ message: {
    chat: { id: chat, type: 'private' }, from: { username: `u${chat}` }, text, date: Math.floor(Date.now() / 1000),
    ...(to ? { reply_to_message: { message_id: to } } : {}), ...extra,
  } });
  tg.press = (data, message, chat = OWNER) => {
    push({ callback_query: { id: 'q', data, message: { message_id: message, chat: { id: chat } } } });
  };
}

export async function fakeTelegram() {
  const tg = {
    name: 'Pool Bot', limit: 0, down: false, reject: 0, typing: 0, nextMessage: 100,
    messages: new Map(), calls: [], updates: [],
  };
  userActions(tg);
  tg.all = () => [...tg.messages.values()];
  tg.find = (pattern, after = 0) => tg.all().find(m => m.id >= after && pattern.test(m.text));
  tg.texts = () => tg.calls.filter(([method]) => method === 'sendMessage').map(([, body]) => body.text);
  const server = createServer((req, res) => {
    let raw = '';
    req.on('data', d => { raw += d; });
    req.on('end', () => reply(tg, req, res, raw));
  });
  return Object.assign(tg, await listen(server));
}
