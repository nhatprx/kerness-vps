// A chat that is open in a terminal: there is no way in, so it is closed there, on request, and goes on.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { needsClaude } from './support/claude-program.mjs';
import { OWNER } from './support/fake-telegram.mjs';
import { agentWorld, checkEveryMessage } from './support/world.mjs';
import { sleep } from './support/wait.mjs';

const STRANGER = OWNER + 624;
const TYPED = 'xin chào "từ" xa $HOME `x`\ndòng 2';

async function picked(w) {
  const n = w.next(), terminal = w.terminal('terminal chat');
  const answer = await w.until('terminal answers', () => w.find(/CLI[^]*ANSWER/, n));
  const chat = { terminal, session: w.session(/terminal chat/), count: w.count() };
  w.press(w.button(answer, /Write to this chat/), answer.id);
  await w.until('picked', () => w.find(/You are in/, n));
  return chat;
}

async function asksBeforeClosing(w, { terminal }) {
  let n = w.next();
  w.say(TYPED);
  await w.until('asks before closing', () => w.find(/open on the computer\. A chat/, n));
  n = w.next();
  w.say('thêm nữa');
  const ask = await w.until('asks once for both', () => w.find(/open on the computer\. A chat/, n));
  await sleep(500);
  assert(!terminal.gone() && !w.saw(/dòng 2/), 'nothing happens before the yes');
  w.press(w.button(ask, /Close it there/), ask.id, STRANGER);
  await sleep(500);
  assert(!terminal.gone());
  w.press(w.button(ask, /Close it there/), ask.id);
  return n;
}

async function closedAndGoesOn(w, chat, asked) {
  await w.until('closed there', () => chat.terminal.gone());
  await w.until('says how to come back', () => w.find(new RegExp(`claude --resume ${chat.session}`), asked));
  await w.until('answers', () => w.find(/ANSWER/, asked));
  assert(w.saw(/^xin chào "từ" xa \$HOME `x`\ndòng 2\n\nthêm nữa$/, chat.session), 'whole text, same session');
  await sleep(300);
  const n = w.next();
  w.say('lần hai');
  await w.until('no more questions', () => w.find(/Working on it/, n));
  await w.until('second answer', () => w.find(/ANSWER/, n));
  assert(w.saw(/lần hai/, chat.session));
  assert.equal(w.count(), chat.count, 'no copy');
}

async function openedAgain(w, { session }) {
  let n = w.next();
  const terminal = w.terminal('--resume', session, 'typed again');
  await w.until('goes on at the computer', () => w.find(/CLI[^]*ANSWER/, n));
  assert(w.saw(/typed again/, session));
  await sleep(500);
  n = w.next();
  w.say('nữa');
  await w.until('asks again', () => w.find(/open on the computer/, n));
  return terminal;
}

async function closedByHand(w, terminal) {
  terminal.close();
  await sleep(500);
  const n = w.next();
  w.say('sau khi đóng');
  await w.until('closed: just runs', () => w.find(/Working on it/, n));
  await w.until('and answers', () => w.find(/ANSWER/, n));
}

test('a chat open in a terminal', { skip: needsClaude({ terminal: true }), timeout: 300_000 }, async t => {
  const w = await agentWorld(t);
  let chat, again;
  await t.test('it is picked in Telegram', async () => { chat = await picked(w); });
  await t.test('it is closed only on the yes of the owner, then goes on in the same session', async () => {
    const asked = await asksBeforeClosing(w, chat);
    await closedAndGoesOn(w, chat, asked);
  });
  await t.test('opened again on the computer, it asks again', async () => { again = await openedAgain(w, chat); });
  await t.test('closed by hand, the message just runs', () => closedByHand(w, again));
  checkEveryMessage(w);
});
