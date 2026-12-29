// A chat that is open in an editor: messages go into it, and both sides show the same conversation.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { needsClaude } from './support/claude-program.mjs';
import { agentWorld, checkEveryMessage, checkNothingOfOursReaches, pickedEditorChat } from './support/world.mjs';
import { sleep } from './support/wait.mjs';

const photo = { file_id: 'b', file_size: 70 };
const sendFile = (w, extra) => w.say('', null, { text: undefined, ...extra });

async function typedInTheEditor(w, { editor }) {
  const n = w.next();
  editor.type('gõ ở IDE');
  await w.until('typed there, shown here', () => w.find(/^<b>You, on the computer<\/b>\n<blockquote>gõ ở IDE<\/blockquote>$/, n));
  await w.until('and answered', () => w.find(/ANSWER/, n));
  await sleep(500);
}

async function typedInTelegram(w, { editor, session }) {
  const n = w.next();
  w.say('tới IDE');
  await w.until('shows in the IDE', () => editor.shown(/tới IDE/));
  await w.until('working there', () => w.find(/Working on it/, n));
  await w.until('answer of the IDE', () => w.find(/IDE[^]*ANSWER/, n));
  assert(!editor.gone() && w.saw(/tới IDE/, session));
  assert(!w.find(/<b>You[^]*tới IDE/, n), 'what came from here is not repeated');
  await sleep(500);
}

async function whileAtWork(w, { editor }) {
  const n = w.next();
  editor.type('wait USETOOL');
  await w.until('asks in the IDE', () => editor.lines.at(-1).type === 'control_request');
  editor.type('gõ lúc bận');
  await w.until('typed at work, shown at once', () => w.find(/You, on the computer[^]*gõ lúc bận/, n), 5000);
  assert.equal(editor.lines.at(-1).type, 'control_request', 'still asking');
  w.say('giữa chừng');
  await w.until('handed over at work', () => w.find(/reads it at its next step/, n));
  assert(!editor.gone());
  editor.allow();
  await w.until('taken in the same turn', () => editor.shown(/giữa chừng/));
  await w.until('one answer', () => w.find(/ANSWER/, n));
  await sleep(3500);
  assert.equal(w.all().filter(m => m.id >= n && /gõ lúc bận/.test(m.text)).length, 1, 'once');
  assert(!w.find(/You, on[^]*giữa chừng/, n));
}

async function pictures(w, { editor }) {
  let n = w.next();
  sendFile(w, { caption: 'xem ảnh', photo: [{ file_id: 's', file_size: 10 }, photo] });
  await w.until('picture in the IDE', () => editor.shown(/"type":"image"[^]*xem ảnh/));
  await w.until('picture answered', () => w.find(/ANSWER/, n));
  await sleep(500);
  n = w.next();
  for (const caption of ['album', undefined]) sendFile(w, { caption, media_group_id: 'g', photo: [photo] });
  await w.until('album is one message', () => editor.shown(/"type":"image"[^]*"type":"image"[^]*album/));
  await w.until('album answered', () => w.find(/ANSWER/, n));
  await sleep(500);
  n = w.next();
  sendFile(w, { document: { file_id: 'p', mime_type: 'application/pdf' } });
  await w.until('other files refused', () => w.find(/Only text and pictures/, n));
}

async function promptsOfThatChat(w) {
  const n = w.next();
  w.say('hỏi quyền USETOOL');
  const prompt = await w.until('its prompts come to Telegram', () => w.find(/Asks to:/, n));
  assert.match(prompt.text, /Asks to: make dir/);
  assert(!/mkdir/.test(prompt.text));
  w.press(w.button(prompt, /Details/), prompt.id);
  await w.until('details when asked for', () => w.find(/<blockquote expandable>mkdir/, prompt.id));
  w.press(w.button(prompt, /Accept/), prompt.id);
  await w.until('allowed from Telegram', () => w.find(/ANSWER/, n));
  await sleep(500);
}

async function questionOfThatChat(w, { editor }) {
  const n = w.next();
  w.say('hỏi dồn ASKQ');
  const question = await w.until('a question from the IDE chat', () => w.find(/Which color/, n));
  w.say('Tím, gõ thẳng');
  await w.until('typed text answers it', () => /Answered: Tím, gõ thẳng/.test(w.message(question.id).text));
  await w.until('goes on after the question', () => w.find(/ANSWER/, question.id + 1));
  assert(/Which color[^]{0,40}Tím/.test(w.api.log.join('\n')));
  const asked = editor.lines.some(l => l.type === 'control_request' && l.request.tool_name === 'AskUserQuestion');
  assert(editor.lines.some(l => l.type === 'control_cancel_request') || !asked, 'the question closes in the editor');
}

test('a chat open in an editor', { skip: needsClaude(), timeout: 300_000 }, async t => {
  const w = await agentWorld(t);
  let chat;
  await t.test('it answers in Telegram and is picked there', async () => { chat = await pickedEditorChat(w); });
  await t.test('what is typed in the editor is shown in Telegram', () => typedInTheEditor(w, chat));
  await t.test('what is typed in Telegram goes into the editor', () => typedInTelegram(w, chat));
  await t.test('while it works, both sides are handed over', () => whileAtWork(w, chat));
  await t.test('pictures and albums go in, other files do not', () => pictures(w, chat));
  await t.test('its permission prompts come to Telegram', () => promptsOfThatChat(w));
  await t.test('its questions are answered by typing', () => questionOfThatChat(w, chat));
  await t.test('nothing of ours reaches the editor', () => checkNothingOfOursReaches(chat.editor));
  checkEveryMessage(w);
});
