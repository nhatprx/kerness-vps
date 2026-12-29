// The API of the Telegram settings. The bot, where there is one, is a stand-in on this computer.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { apiWorld, assertKeys, checkUnreadable } from './support/api-world.mjs';
import { fakeTelegram, TOKEN } from './support/fake-telegram.mjs';

const ACTIONS = ['connect', 'disconnect', 'follow', 'test', 'options'];
const VIEW = 'demo bot linked chatName error send all alerts prompts control link chats reachesEditors editorProblem'
  + ' setsEditors setupProblem';
const refused = error => ({ status: 409, body: { error } });
const UNLINKED = refused('Link Telegram first.');
const NOT_TOKEN = refused('That is not a bot token. It looks like 123456789:AAE… and comes from @BotFather.');

const view = (answer, what) => {
  assert.equal(answer.status, 200, what);
  // bot and chatName are left out until there is one.
  assertKeys({ bot: null, chatName: null, ...answer.body }, VIEW, what);
  return answer.body;
};

function nullError(answer, what) {
  assert.equal(answer.status, 409, what);
  assert.match(answer.body.error, /Cannot read properties of null/, what);
}

test('demo mode: bad bodies, refusals, and what is not refused', async () => {
  const w = await apiWorld({ demo: true });
  const post = (action, body) => w.post(`/api/telegram/${action}`, body);
  try {
    for (const action of ACTIONS) await checkUnreadable(w, `/api/telegram/${action}`);
    for (const body of ['{}', '[]', { token: TOKEN }]) {
      const text = typeof body === 'string' ? body : JSON.stringify(body);
      assert.deepEqual(await post('connect', text), refused('Demo mode: Telegram is disabled.'), text);
      assert.deepEqual(await post('test', text), UNLINKED);
      assert.deepEqual(await post('options', text), UNLINKED);
    }
    nullError(await post('connect', 'null'), 'connect');
    nullError(await post('follow', 'null'), 'follow');
    // Odd: these two are not refused in demo mode.
    view(await post('follow', { all: false }), 'follow');
    view(await post('disconnect', 'null'), 'disconnect');
    assert(!existsSync(join(w.data, 'telegram.json')));
  } finally {
    await w.close();
  }
});

test('without a bot: every action, with nothing sent anywhere', async () => {
  const w = await apiWorld();
  const post = (action, body) => w.post(`/api/telegram/${action}`, body);
  try {
    for (const body of ['', '{}', '[]', '{"token":1}', '{"token":"123:short"}']) {
      assert.deepEqual(await post('connect', body), NOT_TOKEN, body);
    }
    for (const body of ['', '{}', '[]', '{"id":1}', '{"all":"yes"}']) {
      assert.deepEqual(await post('follow', body), refused('No chat given.'), body);
    }
    assert.deepEqual(await post('test', {}), UNLINKED);
    assert.deepEqual(await post('options', { prompts: true }), UNLINKED);
    for (const action of ['connect', 'follow']) nullError(await post(action, 'null'), action);
    assert.equal(view(await post('follow', { send: false }), 'send').send, false);
    assert.equal(view(await post('follow', { all: true }), 'all').send, true);
    view(await post('disconnect', {}), 'disconnect');
    assert(!existsSync(join(w.data, 'telegram.json')));
    assert(!existsSync(join(w.env.CLAUDE_CONFIG_DIR, 'settings.json')));
  } finally {
    await w.close();
  }
});

async function link(w, tg) {
  const post = body => w.post('/api/telegram/connect', body);
  const unknown = await post({ token: `987654321:${'B'.repeat(35)}` });
  assert.deepEqual(unknown, refused('Telegram does not know this token. Copy it again from @BotFather.'));
  const connected = view(await post({ token: ` ${TOKEN} ` }), 'connect');
  assert.deepEqual([connected.bot, connected.linked], ['pool_bot', false]);
  assert.match(connected.link, /^https:\/\/t\.me\/pool_bot\?start=[0-9a-f]{24}$/);
  tg.say(`/start ${connected.link.split('=')[1]}`);
  await w.until('linked', async () => (await w.get('/api/telegram')).body.linked);
}

async function chooseChats(w, tg) {
  const follow = async body => view(await w.post('/api/telegram/follow', body), JSON.stringify(body));
  assert.equal((await follow({ id: 'chat-1', on: false })).all, true);
  assert.deepEqual(w.stored('telegram.json').mute, ['chat-1']);
  assert.equal((await follow({ send: false })).send, false);
  const one = await follow({ id: 'chat-2', on: true });
  assert.deepEqual([one.send, one.all], [true, false]);
  assert.deepEqual(Object.keys(w.stored('telegram.json').follow), ['chat-2']);
  assert.deepEqual(await w.post('/api/telegram/test', 'null'), await w.get('/api/telegram'));
  await w.until('test message', () => tg.find(/Test message from Agent Pool/));
}

// The hook goes into the settings of Claude Code, here in the throwaway folder.
async function switchOptions(w) {
  const file = join(w.env.CLAUDE_CONFIG_DIR, 'settings.json');
  const options = async body => view(await w.post('/api/telegram/options', body), JSON.stringify(body));
  mkdirSync(w.env.CLAUDE_CONFIG_DIR, { recursive: true });
  writeFileSync(file, 'not json');
  const broken = await w.post('/api/telegram/options', { prompts: true });
  assert.equal(broken.status, 409);
  assert.match(broken.body.error, /settings\.json is not valid JSON, so it was left alone/);
  assert.equal((await w.get('/api/telegram')).body.prompts, false, 'taken back');
  await w.post('/api/telegram/options', { control: false });
  writeFileSync(file, '{}');
  assert.equal((await options({ prompts: true })).prompts, true);
  assert.match(readFileSync(file, 'utf8'), /PermissionRequest/);
  assert.equal((await options({ prompts: false, alerts: false, control: 'yes' })).control, false);
  assert.doesNotMatch(readFileSync(file, 'utf8'), /PermissionRequest/);
  assert.equal((await options({})).alerts, false);
  assert.match((await w.post('/api/telegram/options', 'null')).body.error, /Cannot read properties of null/);
}

test('with a stand-in bot: connect, follow, test, options and disconnect', async () => {
  const tg = await fakeTelegram();
  let w;
  try {
    w = await apiWorld({ telegram: tg.url });
    await link(w, tg);
    await chooseChats(w, tg);
    await switchOptions(w);
    const gone = view(await w.post('/api/telegram/disconnect', {}), 'disconnect');
    assert.deepEqual([gone.linked, gone.link], [false, null]);
    assert(!existsSync(join(w.data, 'telegram.json')));
  } finally {
    await w?.close();
    tg.close();
  }
});
