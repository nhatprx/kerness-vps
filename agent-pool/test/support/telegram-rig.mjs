// What the Telegram tests need: a fake Bot API, throwaway folders, Telegram's side of the app alone. The whole app is in
// telegram-app.mjs. AP_TEST_ROOT names another copy of the app, to see a test fail without its fix.
import { spawn, spawnSync } from 'node:child_process';
import { mkdtempSync, realpathSync, rmSync, writeFileSync } from 'node:fs';
import { createServer } from 'node:http';
import { tmpdir } from 'node:os';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const HERE = dirname(fileURLToPath(import.meta.url));
export const SESSION = '11111111-1111-4111-8111-111111111111';
export const ROOT = process.env.AP_TEST_ROOT || resolve(HERE, '..', '..');
export const TOKEN = `123456789:${'A'.repeat(35)}`;
export const OWNER = 42;
// Has Node call itself claude. On Linux version 24 is MainThread to `ps`, whatever it was started as and also with --title.
export const AS_CLAUDE = ['--import', 'data:text/javascript,process.title=%22claude%22'];
export const sleep = ms => new Promise(r => setTimeout(r, ms));
// As a URL, because on Windows a path such as C:\... is not one that import() takes. A name may carry a query
// (`telegram.mjs?<port>`) to get a copy of its own of the module; that belongs on the URL, not in the file's path.
export function fromApp(name) {
  const cut = name.indexOf('?'), file = cut < 0 ? name : name.slice(0, cut);
  const url = pathToFileURL(join(ROOT, 'src', 'server', file));
  if (cut >= 0) url.search = name.slice(cut + 1);
  return import(url.href);
}

const undo = [];
/** Ends all that was started and removes the folders. For after(), so that a test file ends; also done when it exits. */
export function stopAll() {
  const failures = [];
  // One that fails is told of last: the programs whose turn is after it would go on, and the file of tests never end.
  for (const f of undo.splice(0).reverse()) {
    try { f(); } catch (e) { failures.push(e); }
  }
  if (failures.length) throw failures[0];
}
process.on('exit', stopAll);

/** For what ends with a file of tests. */
export const atEnd = f => { undo.push(f); };

export async function until(what, check, ms = 10_000, context = () => '') {
  for (const end = Date.now() + ms; Date.now() < end; await sleep(30)) {
    const value = await check();
    if (value) return value;
  }
  throw new Error(`timeout: ${what}\n${context()}`);
}

/** In a short path: a socket file goes in there. */
export function folder() {
  const dir = realpathSync(mkdtempSync(join(tmpdir(), 'ap-')));
  undo.push(() => rmSync(dir, { recursive: true, force: true, maxRetries: 5, retryDelay: 100 }));
  return dir;
}
export function start(command, args, options) {
  const child = spawn(command, args, options);
  undo.push(() => child.kill('SIGKILL'));
  return child;
}
export async function listen(server) {
  await new Promise(r => server.listen(0, '127.0.0.1', r));
  server.unref();
  return server.address().port;
}
export const freePort = async () => {
  const server = createServer(), port = await listen(server);
  await new Promise(r => server.close(r));
  return port;
};
const body = req => new Promise(done => {
  let raw = '';
  req.on('data', d => { raw += d; }).on('end', () => done(raw));
});

export async function fakeTelegram() {
  const tg = { sent: [], calls: [], updates: [], down: false, url: '' };
  let update = 1, message = 100;
  const add = entry => tg.updates.push({ update_id: update++, ...entry });
  const answers = {
    getMe: () => ({ username: 'pool_bot' }), getWebhookInfo: () => ({ url: '' }), getMyName: () => ({ name: 'Bot' }),
    getFile: () => ({ file_path: 'photos/x.jpg' }),
    async getUpdates(_, res) {
      for (let i = 0; i < 20 && !tg.updates.length; i++) await sleep(25);
      return res.destroyed ? [] : tg.updates.splice(0);
    },
    sendMessage(b) {
      const m = { id: message++, ...b };
      tg.sent.push(m);
      return { message_id: m.id };
    },
    editMessageText(b) {
      Object.assign(tg.sent.find(m => m.id === b.message_id) || {}, { text: b.text });
      return true;
    },
  };
  tg.port = await listen(createServer(async (req, res) => {
    const raw = await body(req), method = req.url.split('/').pop();
    if (req.url.startsWith('/file/')) return res.end('a picture');
    const b = /^\{/.test(raw) ? JSON.parse(raw) : {};
    if (tg.down && method === 'sendMessage') return req.socket.destroy();
    tg.calls.push([method, b]);
    res.end(JSON.stringify({ ok: true, result: await answers[method]?.(b, res) ?? true }));
  }));
  tg.url = `http://127.0.0.1:${tg.port}`;
  tg.say = (text, to, more = {}) => {
    const id = 50_000 + update;
    add({ message: {
      message_id: id, chat: { id: OWNER, type: 'private' }, from: { username: 'u' }, text, date: Math.floor(Date.now() / 1000),
      ...(to ? { reply_to_message: { message_id: to } } : {}), ...more,
    } });
    return id;
  };
  tg.press = data => add({ callback_query: { id: `q${update}`, data, message: { message_id: 1, chat: { id: OWNER } } } });
  tg.all = pattern => tg.sent.filter(m => pattern.test(m.text));
  tg.wait = (pattern, ms) => until(`message ${pattern}`, () => tg.all(pattern)[0], ms, () => tg.sent.map(m => m.text).join('\n--\n'));
  tg.button = (m, pattern) => m.reply_markup.inline_keyboard.flat().find(b => pattern.test(b.text)).callback_data;
  tg.notices = () => tg.calls.filter(([method]) => method === 'answerCallbackQuery').map(([, b]) => b.text);
  return tg;
}

/** Only Telegram's side of the app, linked, with two chats; `got` is what would go to agents. */
export async function linkedTelegram(tg, over = {}, saved = {}) {
  process.env.AP_TELEGRAM_API = tg.url;
  const { createTelegram } = await fromApp(`telegram.mjs?${tg.port}`);      // the address is read when it loads
  const dataDir = folder(), got = [];
  writeFileSync(join(dataDir, 'telegram.json'), JSON.stringify({
    token: TOKEN, bot: 'b', chatId: OWNER, send: true, all: true, control: true, prompts: true, keys: true, current: 'A', ...saved,
  }));
  const chat = (id, title) => ({ id, agent: 'Claude', project: 'shop', title, where: 'IDE' });
  const list = [chat('A', 'first'), chat('B', 'second')];
  const telegram = createTelegram({
    dataDir, getChats: () => list, getChat: id => list.find(c => c.id === id), conversation: async () => null,
    cancelRun: () => false, models: () => ({ models: [], open: true }), setModel: async () => '', state: async () => null,
    sendToAgent: async (c, m) => { got.push([c.id, m.text]); }, ...over,
  });
  await telegram.init();
  return { telegram, got, list };
}

/** Resolves once `ps` calls a process claude: it is given that name (AS_CLAUDE) only while it starts. */
export const calledClaude = child => until('the name of the process',
  () => /claude/.test(spawnSync('ps', ['-o', 'comm=', '-p', String(child.pid)], { encoding: 'utf8' }).stdout));
