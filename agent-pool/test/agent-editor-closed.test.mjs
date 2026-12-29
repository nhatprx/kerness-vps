// A chat of the editor after its tab is closed: runs in the background, and the editor takes it back.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { execFileSync, execSync } from 'node:child_process';
import { statSync } from 'node:fs';
import { join } from 'node:path';
import { CLAUDE, needsClaude } from './support/claude-program.mjs';
import { agentWorld, checkEveryMessage, pickedEditorChat } from './support/world.mjs';
import { sleep } from './support/wait.mjs';

function reply(w, text, what, pattern) {
  const n = w.next();
  w.say(text);
  return w.until(what, () => w.find(pattern, n));
}

async function closedChat(w) {
  const { editor, session } = await pickedEditorChat(w);
  await sleep(500);
  editor.end();
  await w.until('IDE closed', () => editor.gone());
  await sleep(500);
  return session;
}

async function modeOfAClosedChat(w) {
  await reply(w, '/mode accept edits', 'mode of a closed chat', /The mode is now Accept edits[^]*next message/);
  const n = w.next();
  w.say('không hỏi USETOOL');
  await w.until('that run does not ask', () => w.find(/ANSWER/, n));
  assert(!w.find(/Asks to:/, n));
  await sleep(500);
  await reply(w, '/mode manual', 'back to manual', /The mode is now Manual/);
  await reply(w, '/effort high', 'effort of a closed chat', /effort is now high, from your next message on/);
}

const commandOfTheRun = session => execSync('ps -axww -o command', { maxBuffer: 1e8 }).toString().split('\n')
  .find(line => line.includes(`--resume ${session}`) && line.includes('-p ')) || '';

async function openedDuringARun(w, session) {
  const prompt = await reply(w, 'nền USETOOL', 'runs in the background', /Asks to:/);
  assert(/--permission-mode default.*--effort high/.test(commandOfTheRun(session)), 'run with that effort');
  const editor = w.editor({ args: [`--resume=${session}`] });
  editor.type('từ IDE');
  await sleep(2500);
  assert.equal(editor.lines.length, 0, 'waits');
  w.press(w.button(prompt, /Accept/), prompt.id);
  await w.until('then opens', () => editor.shown(/từ IDE/));
  assert(w.saw(/nền USETOOL/, session) && w.saw(/từ IDE/, session));
  await sleep(800);
  const n = w.next();
  w.say('lại vào IDE');
  await w.until('and takes messages', () => editor.shown(/lại vào IDE/));
  await w.until('done', () => w.find(/ANSWER/, n));
  editor.end();
  await w.until('closed 2', () => editor.gone());
}

async function openedBeforeTheSetting(w, session) {
  let n = w.next();
  const editor = w.editor({ args: [`--resume=${session}`], wrapped: false });
  editor.type('không qua wrapper');
  await w.until('direct answers', () => w.find(/ANSWER/, n));
  await sleep(800);
  n = w.next();
  w.say('không tới được');
  const kept = await w.until('says that it is kept', () => w.find(/Kept for a moment/, n));
  const byHand = await w.until('and what to do by hand', () => w.find(/message is kept[\s\S]*Reload Window/, n));
  assert(kept.id < byHand.id, 'in that order');
  await sleep(3000);
  assert(!editor.gone());
  assert(!w.saw(/không tới được/, session), 'nothing ran beside it');
  assert(!w.find(/cannot tell whether|Close it there/, n), 'and nothing is asked');
  editor.end();
  await w.until('closed 3', () => editor.gone());
  const again = w.editor({ args: [`--resume=${session}`] });
  await w.until('it goes in', () => again.shown(/không tới được/));
  await w.until('and is answered', () => w.find(/ANSWER/, n));
  again.end();
  await w.until('closed 4', () => again.gone());
}

function programWithoutTheApp(w) {
  const out = execFileSync(join(w.data, 'claude-in-editor.sh'), [CLAUDE, '--version'], { env: w.env });
  assert.match(out.toString(), /Claude Code/);
  assert.equal(statSync(join(w.data, 'route.sock')).mode & 0o777, 0o600);
}

test('a chat of the editor whose tab is closed', { skip: needsClaude(), timeout: 300_000 }, async t => {
  const w = await agentWorld(t);
  let session;
  await t.test('it is picked, then closed', async () => { session = await closedChat(w); });
  await t.test('mode and effort hold from the next message on', () => modeOfAClosedChat(w));
  await t.test('opened in the editor during a run, it waits for the run', () => openedDuringARun(w, session));
  const kept = 'opened before the setting was there, its message is kept and goes in once it is opened again';
  await t.test(kept, () => openedBeforeTheSetting(w, session));
  await t.test('the wrapper works for anything but a chat, and its socket is private', () => programWithoutTheApp(w));
  checkEveryMessage(w);
});
