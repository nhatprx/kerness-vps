// Reading along: the list of chats, what an open chat shows, the files an answer names, and sending off and on.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { rmSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { needsClaude } from './support/claude-program.mjs';
import { PNG } from './support/fake-telegram.mjs';
import { agentWorld, checkEveryMessage } from './support/world.mjs';
import { sleep } from './support/wait.mjs';

// The labels of the buttons older versions showed, which a phone may still have.
const CHATS = '\u{1F4AC} Chats', SENDING = '\u{1F514} Sending: on';
const PICTURE = 'biểu đồ (1).png';

async function answered(w, prompt) {
  const n = w.next();
  const session = (await w.print(prompt)).session_id;
  await w.until('answer arrives', () => w.find(/ANSWER/, n));
  return session;
}

async function opened(w) {
  const chat = { other: await answered(w, 'another chat'), session: await answered(w, 'lần hai') };
  const n = w.next();
  w.say(CHATS);
  const list = await w.until('list', () => w.find(/Tap a chat/, n));
  assert.equal(list.reply_markup.inline_keyboard.flat().every(b => b.callback_data.startsWith('o:')), true);
  w.press(`o:${w.key(chat.session)}`, list.id);
  await w.until('chat opened: what I wrote', () => w.find(/<b>You<[^]*lần hai/, list.id));
  await w.until('chat opened: answers', () => w.find(/ANSWER/, list.id));
  await w.until('says where typing goes', () => w.all().find(m => m.id > list.id && /You are in/.test(m.text)));
  await w.until('named after the chat', () => w.tg.name.startsWith('shop'));
  const keyboard = w.all().filter(m => m.reply_markup?.keyboard).at(-1).reply_markup.keyboard;
  assert.deepEqual(keyboard.flat().map(b => b.text), ['Chats', 'Exit chat', 'Model', 'Mode']);
  return chat;
}

// What the agent writes on the way comes whole and at once, in the open chat only.
async function onTheWay(w, { session }) {
  const written = `GIỮA CHỪNG ${'một đoạn dài '.repeat(30)}HẾT`, n = w.next();
  w.write(session, written);
  await w.until('written on the way, shown whole', () => w.find(/^GIỮA CHỪNG [^]*HẾT$/, n), 6000);
  const typing = w.tg.typing;
  await w.until('typing is shown', () => w.tg.typing > typing, 6000);
}

async function answerWithFiles(w, { session }) {
  writeFileSync(join(w.work, PICTURE), PNG);
  writeFileSync(join(w.work, 'code.js'), 'x');
  const n = w.next();
  const text = 'XONG RỒI: [ảnh](bi%E1%BB%83u%20%C4%91%E1%BB%93%20(1).png), [mã](code.js#L1), `khong-co.pdf`';
  w.write(session, text, 'end_turn');
  const answer = await w.until('answer offers its file', () => w.find(/XONG RỒI/, n));
  assert.deepEqual(answer.reply_markup.inline_keyboard.flat().map(b => b.text), [`Get ${PICTURE}`]);
  await sleep(1200);
  const typing = w.tg.typing;
  await sleep(5200);
  assert.equal(w.tg.typing, typing, 'not typing once done');
  return answer;
}

async function fileOnRequest(w, answer) {
  assert(!w.all().some(m => m.via), 'nothing sent by itself');
  w.press(w.button(answer, /^Get/), answer.id);
  const file = await w.until('file on request', () => w.all().find(m => m.id > answer.id && m.via));
  assert.equal(file.via, 'sendPhoto');
  rmSync(join(w.work, PICTURE));
  const n = w.next();
  w.press(w.button(answer, /^Get/), answer.id);
  await w.until('file is gone', () => w.find(/was not sent: it is no longer there/, n));
}

async function otherChatsOnlyInSteps(w, { other }) {
  const n = w.next();
  w.write(other, `CHAT KHÁC ${'x '.repeat(90)}HẾT`);
  await sleep(4500);
  assert(!w.find(/^CHAT KHÁC/, n), 'other chats: only among the steps');
}

const state = w => w.app.api('/api/telegram');

async function sendingOff(w) {
  let n = w.next();
  w.say(SENDING);
  await w.until('old button explained', () => w.find(/mute this chat in Telegram/, n));
  assert((await state(w)).send);
  await w.app.api('/api/telegram/follow', { send: false });
  w.say('khi đang tắt');
  await w.until('its answer still comes', () => w.find(/ANSWER/, n));
  const now = await state(w);
  assert(!now.send && now.all, 'the choice is left as it was');
  await sleep(500);
  n = w.next();
  await w.print('silent');
  await sleep(3500);
  assert(!w.find(/ANSWER/, n), 'nothing is sent while off');
}

async function sendingOnAgain(w) {
  const n = w.next();
  await w.app.api('/api/telegram/follow', { send: true });
  await w.print('loud');
  await w.until('sent when on again', () => w.find(/ANSWER/, n));
  await sleep(3200);
  assert.equal(w.all().filter(m => m.id >= n && /ANSWER/.test(m.text)).length, 1, 'what was said while off is not sent later');
}

async function leftAndPickedAgain(w) {
  const n = w.next();
  w.say('Exit chat');
  await w.until('left', () => w.find(/You left/, n));
  await w.until('its own name again', () => w.tg.name === 'Pool Bot');
  w.say('gửi ai đây');
  const which = await w.until('asks which chat', () => w.find(/Which chat is this for/, n));
  w.tg.limit = 2;
  const chosen = which.reply_markup.inline_keyboard[0][0].callback_data.split(':').slice(1).join(':');
  w.press(`s:${chosen}`, which.id);
  await w.until('says the name comes later', () => w.find(/limits how often/, n));
  await w.until('renamed when allowed', () => w.tg.name.startsWith('shop'));
  await w.until('that one answers', () => w.find(/ANSWER/, n));
  await sleep(500);
}

test('reading along in Telegram', { skip: needsClaude(), timeout: 300_000 }, async t => {
  const w = await agentWorld(t);
  let chat, answer;
  await t.test('a chat is opened from the list and the bot takes its name', async () => { chat = await opened(w); });
  await t.test('what is written on the way is shown', () => onTheWay(w, chat));
  await t.test('an answer offers the files it names', async () => { answer = await answerWithFiles(w, chat); });
  await t.test('a file is sent only when asked for', () => fileOnRequest(w, answer));
  await t.test('another chat is not quoted whole', () => otherChatsOnlyInSteps(w, chat));
  await t.test('with sending off, only what was asked from Telegram comes', () => sendingOff(w));
  await t.test('sending on again does not send the past', () => sendingOnAgain(w));
  await t.test('after leaving, it asks which chat, and the name follows when allowed', () => leftAndPickedAgain(w));
  checkEveryMessage(w);
});
