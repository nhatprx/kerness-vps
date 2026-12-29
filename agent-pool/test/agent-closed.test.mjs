// A chat that is open nowhere: writing to it from Telegram goes on in the same session.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readdirSync, readFileSync, statSync } from 'node:fs';
import { join } from 'node:path';
import { needsClaude } from './support/claude-program.mjs';
import { agentWorld, checkEveryMessage } from './support/world.mjs';
import { sleep } from './support/wait.mjs';

const made = w => readdirSync(w.work).length;
const answers = (w, from = 0) => w.all().filter(m => m.id >= from && /ANSWER/.test(m.text)).length;

async function refusedWhileOff(w) {
  const first = (await w.print('hello')).session_id;
  const answer = await w.until('answer arrives', () => w.find(/ANSWER/));
  w.say('do it');
  await w.until('refused while off', () => w.find(/Writing to agents is off/));
  assert(w.find(/Linked/).reply_markup.keyboard, 'buttons under the text field');
  return { first, answer };
}

async function turnedOn(w, chat) {
  const n = w.next();
  await w.app.api('/api/telegram/options', { control: true });
  const hooks = w.settings().hooks;
  assert.equal(hooks.PermissionRequest.length, 2);
  assert.equal(hooks.Stop[0].hooks[0].async, true);
  assert(hooks.SessionStart);
  assert.equal(readdirSync(join(w.data, 'claude-backups')).length, 1);
  let start = Date.now();
  await w.print('one-off');
  assert(Date.now() - start < 9000, 'claude -p is not held up');
  start = Date.now();
  await w.print('nested', { extra: { CLAUDE_CODE_ENTRYPOINT: 'claude-vscode' } });
  assert(Date.now() - start < 9000, 'nor one started from the IDE');
  w.say('old one', chat.answer.id, { date: Math.floor(Date.now() / 1000) - 900 });
  await w.until('stale command refused', () => w.find(/sent a while ago/, n));
}

async function goesOnAndAsks(w, chat) {
  await w.until('one-off answers in', () => answers(w) >= 3);
  const before = w.count();
  let n = w.next();
  w.say('please USETOOL', chat.answer.id);
  await w.until('runs in place', () => w.find(/Working on it/, n));
  const prompt = await w.until('permission asked', () => w.find(/Asks to: make dir/, n));
  w.press(w.button(prompt, /Accept/), prompt.id, 666);
  await sleep(700);
  assert(!made(w), 'a stranger cannot allow');
  w.press(w.button(prompt, /Accept/), prompt.id);
  await w.until('ran after allowing', () => made(w) === 1);
  await w.until('answer', () => w.find(/ANSWER/, n));
  assert(w.saw(/please USETOOL/, chat.first));
  assert.equal(w.count(), before, 'no copy is made');
  n = w.next();
  w.press(`o:${w.key(chat.first)}`, 1);
  await w.until('opened', () => w.find(/You are in/, n));
}

async function keptWhileBusy(w, chat) {
  await sleep(300);
  const n = w.next();
  w.say('again USETOOL');
  const prompt = await w.until('just typing goes to the same chat', () => w.find(/Asks to:/, n));
  await w.until('in its transcript', () => w.saw(/again USETOOL/, chat.first));
  w.say('second while busy');
  await w.until('busy: kept for later', () => w.find(/still working\. This is sent/, n));
  w.say('third while busy');
  w.say('use another name', prompt.id);
  await w.until('refused with words', () => /Refused: use another name/.test(w.message(prompt.id).text));
  await w.until('answer after refusal', () => w.find(/ANSWER/, n));
  await w.until('then what was kept', () => w.saw(/^second while busy\n\nthird while busy$/, chat.first));
  await w.until('and its answer', () => answers(w, n) === 2);
  assert.equal(made(w), 1);
}

async function stopped(w) {
  await sleep(500);
  const n = w.next();
  w.say('stop me USETOOL');
  await w.until('third', () => w.find(/Asks to:/, n));
  const working = w.find(/Working on it/, n);
  w.press(w.button(working, /Stop/), working.id);
  await w.until('stopped', () => w.find(/Stopped\./, n));
}

// Typed under the answer of another chat it still goes to the one picked; a reply goes elsewhere once.
async function otherChat(w) {
  await sleep(500);
  const n = w.next();
  const session = (await w.print('another chat')).session_id;
  const answer = await w.until('the other answers', () => w.find(/ANSWER/, n));
  return { session, answer };
}

async function pickStays(w, chat, other) {
  let n = w.next();
  w.say('under the other');
  await w.until('goes to the one picked', () => w.saw(/under the other/, chat.first));
  await w.until('it answers', () => w.find(/ANSWER/, n));
  assert(!w.find(/Which chat/, n));
  await sleep(500);
  n = w.next();
  w.say('a reply', other.answer.id);
  await w.until('a reply goes to its chat', () => w.saw(/a reply/, other.session));
  await w.until('B answers', () => w.find(/ANSWER/, n));
  await sleep(500);
  n = w.next();
  w.say('back again');
  await w.until('and the pick stays', () => w.saw(/back again/, chat.first));
  const last = await w.until('answers', () => w.find(/ANSWER/, n));
  assert.match(last.reply_markup.input_field_placeholder, /^To: shop/);
}

async function filesArePrivate(w) {
  const hook = JSON.parse(readFileSync(join(w.data, 'telegram-hook.json'), 'utf8'));
  const response = await fetch(`http://127.0.0.1:${hook.port}/hooks/agent-pool-claude`, { method: 'POST', body: '{}' });
  assert.equal(response.status, 401);
  for (const name of ['telegram.json', 'telegram-hook.json', 'telegram-run.json']) {
    assert.equal(statSync(join(w.data, name)).mode & 0o777, 0o600, name);
  }
}

test('a closed chat is written to from Telegram', { skip: needsClaude(), timeout: 300_000 }, async t => {
  const w = await agentWorld(t, { control: false });
  let chat, other;
  await t.test('nothing is taken while writing is off', async () => { chat = await refusedWhileOff(w); });
  await t.test('turning it on installs the hooks and holds nothing up', () => turnedOn(w, chat));
  await t.test('the message runs in the same session and permission is asked', () => goesOnAndAsks(w, chat));
  await t.test('what is typed while it works is kept, and a reply refuses', () => keptWhileBusy(w, chat));
  await t.test('a run can be stopped', () => stopped(w));
  await t.test('typing goes to the picked chat, a reply to its own', async () => {
    other = await otherChat(w);
    await pickStays(w, chat, other);
  });
  await t.test('the files with secrets are private and the hook wants its secret', () => filesArePrivate(w));
  checkEveryMessage(w);
});
