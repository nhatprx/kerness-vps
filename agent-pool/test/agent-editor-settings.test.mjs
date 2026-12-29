// Model, effort, ultracode, mode and Stop for a chat that is open in an editor.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { needsClaude } from './support/claude-program.mjs';
import { agentWorld, checkEveryMessage, checkNothingOfOursReaches, pickedEditorChat } from './support/world.mjs';
import { sleep } from './support/wait.mjs';

/** Says `text` and waits for the message matching `pattern` that follows. */
function reply(w, text, what, pattern) {
  const n = w.next();
  w.say(text);
  return w.until(what, () => w.find(pattern, n));
}
/** Presses the button matching `label` and waits for the message that follows. */
function pressed(w, message, label, what, pattern) {
  const n = w.next();
  w.press(w.button(message, label), message.id);
  return w.until(what, () => w.find(pattern, n));
}

async function model(w, { editor }) {
  const menu = await reply(w, 'Model', 'models offered', /Which one should it use/);
  w.press(w.button(menu, /Haiku/), menu.id);
  await w.until('model changed in the IDE', () => w.find(/The model is now Haiku/, menu.id + 1));
  await reply(w, 'sau khi đổi model', 'answered by it', /ANSWER/);
  assert.match(editor.model(), /haiku/);
  await reply(w, '/model opus', 'by its name too', /The model is now Opus/);
  assert(/The effort is \w+/.test(menu.text), 'says the effort');
  return menu;
}

async function effort(w, menu) {
  await pressed(w, menu, /^Extra high effort/, 'effort by button', /The effort is now extra high/);
  await reply(w, '/effort low', 'effort by name', /The effort is now low/);
  await reply(w, 'Model', 'and it is read back', /The effort is low\./);
  await pressed(w, menu, /Turn ultracode on/, 'ultracode on', /Ultracode is now on/);
  const on = await reply(w, 'Model', 'ultracode is read back', /Ultracode is on/);
  await pressed(w, on, /Turn ultracode off/, 'ultracode off', /Ultracode is now off/);
}

async function mode(w, { editor }) {
  const menu = await reply(w, 'Mode', 'modes offered', /The mode is Manual\. What may it do/);
  await pressed(w, menu, /^Auto/, 'mode by button', /The mode is now Auto/);
  await w.until('the editor is told', () => editor.mode() === 'auto');
  await reply(w, '/mode plan', 'mode by name', /The mode is now Plan/);
  await reply(w, '/mode bypassPermissions', 'no such mode here', /There is no mode called/);
  const n = w.next();
  w.say('/mode manual');
  await w.until('manual again', () => w.find(/The mode is now Manual/, n) && editor.mode() === 'default');
}

async function unknownNames(w) {
  await reply(w, '/effort huge', 'unknown effort', /There is no effort called huge/);
  assert(!/effortLevel/.test(readFileSync(join(w.config, 'settings.json'), 'utf8')), 'only this chat');
  await reply(w, 'sau khi đổi effort', 'answers at that effort', /ANSWER/);
  await sleep(500);
  await reply(w, '/model nope', 'unknown model', /There is no model called nope/);
  await sleep(300);
}

async function stopped(w, { editor }) {
  let n = w.next();
  w.say('dừng USETOOL');
  await w.until('at work', () => w.find(/Asks to:/, n));
  const working = w.find(/Working on it/, n);
  w.press(w.button(working, /Stop/), working.id);
  const interrupted = () => editor.lines.at(-1).type === 'result'
    || editor.lines.some(l => /interrupted by user/.test(JSON.stringify(l)));
  await w.until('interrupted', interrupted);
  assert(!editor.gone());
  checkNothingOfOursReaches(editor);
  await sleep(500);
  n = w.next();
  w.say('sau khi dừng');
  await w.until('goes on after a stop', () => w.find(/ANSWER/, n));
  editor.end();
  await w.until('IDE closed', () => editor.gone());
  assert.equal(editor.child.exitCode, 0);
}

test('settings of a chat open in an editor', { skip: needsClaude(), timeout: 300_000 }, async t => {
  const w = await agentWorld(t);
  let chat, menu;
  await t.test('it is picked', async () => { chat = await pickedEditorChat(w); });
  await t.test('the model is changed by button and by name', async () => { menu = await model(w, chat); });
  await t.test('effort and ultracode are changed and read back', () => effort(w, menu));
  await t.test('the mode is changed and the editor is told', () => mode(w, chat));
  await t.test('unknown names are refused, and nothing is written to the settings', () => unknownNames(w));
  await t.test('Stop interrupts, and the chat goes on', () => stopped(w, chat));
  checkEveryMessage(w);
});
