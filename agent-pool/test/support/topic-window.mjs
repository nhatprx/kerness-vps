// The bot linked to a Telegram that gives each chat a topic: `w.tg` keeps what was sent, by its topic, and refuses what
// `w.trouble` says. `w.got` is what went to agents.
import { writeFileSync } from 'node:fs';
import { createServer } from 'node:http';
import { join } from 'node:path';
import { atEnd, folder, fromApp, listen, sleep, until } from './telegram-rig.mjs';

const OWNER = 42, TOKEN = `123456789:${'A'.repeat(35)}`;
export const refuse = (code, description, parameters) => ({ ok: false, error_code: code, description, parameters });

function fake(w) {
  let message = 100, thread = 900;
  const add = (b, more) => {
    const m = { id: message++, thread: b.message_thread_id ?? null, html: b.rich_message?.html, ...b, ...more };
    w.sent.push(m);
    return { message_id: m.id };
  };
  const find = b => w.sent.find(m => m.id === b.message_id);
  return {
    getMe: () => ({ username: 'pool_bot', has_topics_enabled: w.topics }), getMyName: () => ({ name: 'Pool' }),
    getFile: () => ({ file_path: 'photos/x.jpg' }),
    // One that was given up meanwhile takes nothing: the next one is there for it, as with the real Telegram.
    async getUpdates(_, res) {
      for (let i = 0; i < 20 && !w.updates.length; i++) await sleep(10);
      return res.destroyed ? [] : w.updates.splice(0);
    },
    createForumTopic(b) {
      w.threads.push({ id: ++thread, name: b.name });
      return { message_thread_id: thread };
    },
    sendMessage: add, sendRichMessage: add,
    editMessageText: b => (find(b) ? !!Object.assign(find(b), { html: b.rich_message?.html, text: b.text, reply_markup: b.reply_markup })
      : refuse(400, 'Bad Request: message to edit not found')),
    pinChatMessage(b) {
      w.pinned = b.message_id;
      return true;
    },
    getChat: () => ({ id: OWNER, ...(w.pinned ? { pinned_message: { message_id: w.pinned } } : {}) }),
  };
}

export async function topicWindow({ topics = true, saved = {}, ...over } = {}) {
  const w = { sent: [], calls: [], updates: [], threads: [], got: [], cancelled: [], topics, pinned: null, trouble: () => null };
  const methods = fake(w);
  const port = await listen(createServer(async (req, res) => {
    let raw = '';
    for await (const d of req) raw += d;
    if (req.url.startsWith('/file/')) return res.end('a picture');
    const method = req.url.split('/').pop(), form = raw.startsWith('--'), b = form ? { form: raw } : JSON.parse(raw || '{}');
    w.calls.push([method, b]);
    const got = await w.trouble(method, b) || await (methods[method] || (() => true))(b, res);
    res.end(JSON.stringify(got.ok === false ? got : { ok: true, result: got }));
  }));
  process.env.AP_TELEGRAM_API = `http://127.0.0.1:${port}`;
  const { createTelegram } = await fromApp(`telegram.mjs?${port}`);
  const dataDir = folder(), chat = (id, title, more) => ({ id, agent: 'Claude', project: 'shop', title, where: 'IDE', ...more });
  writeFileSync(join(dataDir, 'telegram.json'), JSON.stringify({
    token: TOKEN, bot: 'b', chatId: OWNER, send: true, all: true, control: true, prompts: true, keys: true, topicMode: topics, ...saved,
  }));
  w.chats = [chat('A', 'first'), chat('B', 'second')];
  w.telegram = createTelegram({
    dataDir, getChats: () => w.chats, getChat: id => w.chats.find(c => c.id === id), conversation: async () => null,
    cancelRun: async id => !!w.cancelled.push(id), models: () => ({ models: [], open: true }), setModel: async () => '',
    state: async () => null, overview: async () => w.overview, sendToAgent: async (c, m) => { w.got.push([c.id, m]); }, ...over,
  });
  atEnd(() => w.telegram.close());
  await w.telegram.init();
  let update = 1;
  const push = x => w.updates.push({ update_id: update++, ...x }), user = { id: OWNER, type: 'private' };
  w.say = (text, thread, more = {}) => push({ message: {
    message_id: 5000 + update, chat: user, date: Math.floor(Date.now() / 1000), ...(text ? { text } : {}),
    ...(thread ? { message_thread_id: thread } : {}), ...more,
  } });
  w.press = (data, m) => push({ callback_query: { id: 'q', data, message: { message_id: m.id, chat: user, message_thread_id: m.thread } } });
  w.stop = (thread, draft) => push({ stopped_message_generation: { chat: user, message_thread_id: thread, draft_id: draft } });
  w.answer = (id, text, at = Date.now()) => w.telegram.answer(w.chats.find(c => c.id === id), { text, at });
  w.find = (pattern, from = 0) => w.sent.slice(from).find(m => pattern.test(m.html ?? m.text));
  w.wait = (pattern, from) => until(`${pattern}`, () => w.find(pattern, from), 8000, () => w.sent.map(m => m.html ?? m.text).join('\n'));
  w.drafts = () => w.calls.filter(([m]) => m === 'sendRichMessageDraft').map(([, b]) => b);
  /** A chat that has a topic. */
  w.withTopic = async id => {
    w.answer(id, `begin ${id}`);
    return (await w.wait(new RegExp(`begin ${id}`))).thread;
  };
  return w;
}
