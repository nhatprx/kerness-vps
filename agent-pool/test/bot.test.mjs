// The bot reading made-up transcripts: linking, following chats, what is sent and what never is.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { existsSync, statSync } from 'node:fs';
import { join } from 'node:path';
import { botWorld, CLAUDE_CHAT, CODEX_CHAT, request } from './support/bot-world.mjs';
import { OWNER, TOKEN } from './support/fake-telegram.mjs';
import { claudeAnswer, codexAnswer } from './support/transcript-lines.mjs';
import { sleep } from './support/wait.mjs';

const STRANGER = OWNER + 624;
const connect = (w, token) => w.app.api('/api/telegram/connect', { token });
const follow = (w, body) => w.app.api('/api/telegram/follow', body);

async function connecting(w) {
  assert.match((await connect(w, 'nope')).error, /not a bot token/);
  assert.match((await connect(w, `123456789:${'B'.repeat(35)}`)).error, /does not know/);
  const state = await connect(w, TOKEN);
  assert.match(state.link, /pool_bot\?start=\w{24}/);
  assert(!JSON.stringify(state).includes(TOKEN));
  // Windows has no file modes: there the folder of the app is the user's own.
  if (process.platform !== 'win32') assert.equal(statSync(join(w.data, 'telegram.json')).mode & 0o777, 0o600);
  return state.link.split('=')[1];
}

async function linking(w, code) {
  const say = (chat, text) => w.tg.say(text, undefined, {}, chat);
  say(STRANGER, '/start wrong');
  say(OWNER, `/start ${code}`);
  await w.until('linked', async () => (await w.state()).linked);
  say(STRANGER, `/start ${code}`);
  say(STRANGER, '/chats');
  await w.until('the bot says so', () => w.text(/Linked/));
  assert.equal((await w.state()).send && (await w.state()).all, true, 'a new link sends everything');
  await w.until('commands are set', () => w.tg.calls.some(([method]) => method === 'setMyCommands'));
  await follow(w, { all: false });
  assert.equal((await w.state()).send, false);
  const chats = (await w.state()).chats;
  assert.equal(chats.length, 2, 'unknown transcript not listed');
}

async function followedOnly(w) {
  w.claude.add(claudeAnswer('NOT FOLLOWED'));
  await sleep(3300);
  assert(!w.tg.texts().join().match(/NOT FOLLOWED|OLD ANSWER/));
}

async function finalAnswer(w) {
  await follow(w, { id: CLAUDE_CHAT, on: true });
  await sleep(20);
  const whole = claudeAnswer('Done **ok** <b> & `x<y`\n```js\nif (a<b) {}\n```\nend');
  w.claude.add(claudeAnswer('STEP', 'tool_use') + claudeAnswer('SUB', 'end_turn', 0, { isSidechain: true }) + whole.slice(0, 60));
  await sleep(3200);
  w.claude.add(whole.slice(60));
  await w.until('the whole answer', () => w.text(/Done/));
  assert(!w.tg.texts().join().match(/SUB|OLD|NOT FOLLOWED/));
  assert(w.tg.texts().every(text => !/STEP/.test(text) || /^Working: /.test(text)));
}

async function telegramDownAndRefusing(w) {
  w.tg.down = true;
  w.tg.reject = 1;
  w.claude.add(claudeAnswer('WHILE DOWN'));
  await sleep(3500);
  w.tg.down = false;
  await w.until('sent after it is back', () => w.text(/WHILE DOWN/));
}

async function longAnswer(w) {
  const before = w.tg.texts().length;
  w.claude.add(claudeAnswer('line of text\n'.repeat(2500)));
  await w.until('six parts', () => w.tg.texts().length >= before + 6);
  await sleep(300);
  const parts = w.tg.texts().slice(before), count = (text, tag) => (text.match(tag) || []).length;
  assert.equal(parts.length, 6);
  assert(parts.every(text => text.length <= 4096 && count(text, /<pre>/g) === count(text, /<\/pre>/g)));
  assert.match(parts[5], /Too long/);
}

async function strangersButtons(w) {
  w.tg.press('o:x', 1, STRANGER);
  await follow(w, { id: CODEX_CHAT, on: true });
  await w.until('codex followed', async () => (await w.state()).chats.find(c => c.id === CODEX_CHAT).followed);
  assert.equal((await w.state()).all, false);
  w.codex.add(codexAnswer('CODEX DONE'));
  await w.until('the answer of Codex', () => w.text(/CODEX DONE/));
}

async function proxyRestart(w) {
  const before = w.tg.texts().length;
  await w.app.api('/api/proxy/stop', {});
  await sleep(2500);
  await w.app.startProxy();
  await sleep(3200);
  await request(w, CLAUDE_CHAT);
  await sleep(3500);
  assert.equal(w.tg.texts().length, before, 'no repeats after a proxy restart');
  w.claude.add(claudeAnswer('AFTER RESTART'));
  await w.until('following goes on', () => w.text(/AFTER RESTART/));
}

async function disconnecting(w) {
  const unaddressed = ['answerCallbackQuery', 'setMyCommands', 'setMySettings'];
  const elsewhere = w.tg.calls.filter(([method, body]) => !unaddressed.includes(method) && body.chat_id !== OWNER);
  const text = 'This bot is not linked yet. Open it with the link shown in Agent Pool: Settings > Telegram.';
  assert.deepEqual(elsewhere, [['sendMessage', { chat_id: STRANGER, text }]], 'only the linked chat is written to, but for this');
  await w.app.api('/api/telegram/disconnect', {});
  assert(!existsSync(join(w.data, 'telegram.json')));
}

test('the bot with made-up transcripts', { timeout: 240_000 }, async t => {
  const w = await botWorld(t);
  let code;
  await t.test('a wrong token is refused and the real one is kept private', async () => { code = await connecting(w); });
  await t.test('only the holder of the code is linked', () => linking(w, code));
  await t.test('nothing of a chat that is not followed is sent', () => followedOnly(w));
  await t.test('the final answer of a followed chat is sent once it is whole', () => finalAnswer(w));
  await t.test('an answer survives Telegram being down or refusing the formatting', () => telegramDownAndRefusing(w));
  await t.test('a long answer is split and cut', () => longAnswer(w));
  await t.test('a Codex chat is followed, and a stranger\'s button does nothing', () => strangersButtons(w));
  await t.test('after a proxy restart nothing is repeated', () => proxyRestart(w));
  await t.test('disconnecting removes the token', () => disconnecting(w));
});
