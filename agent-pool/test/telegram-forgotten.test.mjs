// Chats that the proxy does not know any more, after an hour without a request or a start of the app: a message from Telegram
// still reaches them, where they are open and where they are not.
import assert from 'node:assert/strict';
import { after, test } from 'node:test';
import { app } from './support/telegram-app.mjs';
import { fakeTelegram, stopAll, until } from './support/telegram-rig.mjs';
import { keyOf } from '../src/server/telegram-text.mjs';
import { topicWindow } from './support/topic-window.mjs';

after(stopAll);

/** The app started again, with a proxy that knows no chat. */
async function startedAgain(world) {
  await world.restart(() => { world.pool.knows = false; });
  await until('the app', () => world.api('/api/telegram').then(t => t.linked, () => false), 30_000);
}
const gotBy = (world, tg, text) => until(text, () => world.runs().find(r => r.got === text), 20_000,
  () => JSON.stringify([world.runs(), tg.sent.slice(-3).map(m => m.text)]));

test('a chat that is open in an editor gets its message after the app was started again', { timeout: 90_000 }, async () => {
  const tg = await fakeTelegram(), world = await app(tg, { from: 'claude-vscode' });
  const { child } = await world.editor();
  tg.say('before');
  const { pid } = await gotBy(world, tg, 'before');
  await startedAgain(world);
  // Listed without a message: the program in the editor has found the app, and the proxy knows nothing.
  await until('the chat is listed', async () => (await world.api('/api/telegram')).chats.length === 1, 20_000);
  tg.say('after');
  assert.equal((await gotBy(world, tg, 'after')).pid, pid, 'the same Claude Code, not one beside it');
  assert.equal(tg.all(/Which chat|nothing to write to/).length, 0);
  child.stdin.end();
});

test('a chat that is open nowhere goes on in the background after the app was started again', { timeout: 90_000 }, async () => {
  const tg = await fakeTelegram(), world = await app(tg);
  await startedAgain(world);
  assert.equal((await world.api('/api/telegram')).chats.length, 0);
  tg.say('after a night');
  await tg.wait(/ANSWER to after a night/, 20_000);
  assert.equal(world.runs().filter(r => r.start === 'after a night').length, 1, 'sent once');
  assert.equal(tg.all(/Which chat|nothing to write to/).length, 0);
});

test('a message written while the app was closed goes into the chat that is open in an editor', { timeout: 90_000 }, async () => {
  const tg = await fakeTelegram(), world = await app(tg, { from: 'claude-vscode' }), { child } = await world.editor();
  tg.say('before');
  const { pid } = await gotBy(world, tg, 'before'), sent = tg.sent.length;
  await world.restart(() => {
    world.pool.knows = false;
    tg.say('meanwhile');
  });
  assert.equal((await gotBy(world, tg, 'meanwhile')).pid, pid);
  assert.deepEqual(tg.sent.slice(sent).filter(m => /Which chat|nothing to write|close it|Reload/.test(m.text)), []);
  child.stdin.end();
});

test('what is typed in the topic of a forgotten chat finds it again', async () => {
  const asked = [], w = await topicWindow({ recall: async id => {
    asked.push(id);
    w.chats.push(...away.splice(0));
  } });
  const a = await w.withTopic('A'), away = w.chats.splice(0, 1);
  w.say('good morning', a);
  await until('sent', () => w.got.length);
  assert.deepEqual([w.got[0][0], w.got[0][1].text, asked], ['A', 'good morning', ['A']]);
  w.say('again', a);
  await until('sent', () => w.got.length === 2);
  assert.deepEqual(asked, ['A'], 'one that is known is not looked for');
});

test('a button works in the topic of a chat that is known but not listed any more', async () => {
  const listed = [], w = await topicWindow({ getChats: () => listed, recall: async () => { listed.push(...w.chats); } });
  const thread = await w.withTopic('A');
  w.press(`o:${keyOf('A')}`, { id: 1, thread });
  const said = () => w.calls.find(([method]) => method === 'answerCallbackQuery')?.[1].text;
  await until('the tap is answered', said);
  assert.equal(said(), 'It is in its topic now.');
});

test('a chat that cannot be found again is asked about, and the bot goes on', async () => {
  const w = await topicWindow({ recall: async () => { throw new Error('no such file'); } }), a = await w.withTopic('A');
  w.chats.splice(0, 1);
  w.say('hello', a);
  await w.wait(/Which chat is this for/);
  assert.equal(w.got.length, 0);
});
