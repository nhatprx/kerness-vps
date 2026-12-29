// A topic for each chat: where answers go, whom what is typed reaches, and what happens when Telegram does not play along.
import assert from 'node:assert/strict';
import { after, test } from 'node:test';
import { sleep, stopAll, until } from './support/telegram-rig.mjs';
import { refuse, topicWindow } from './support/topic-window.mjs';

after(stopAll);
const keys = m => m.reply_markup.keyboard.flat().map(b => b.text);

test('each chat gets one topic, also when much is sent at once', async () => {
  const w = await topicWindow();
  for (let i = 0; i < 3; i++) for (const id of ['A', 'B']) w.answer(id, `answer ${i} of ${id}`, Date.now() + i);
  await until('all', () => w.sent.length === 6);
  assert.deepEqual(w.threads.map(x => x.name), ['shop · first', 'shop · second']);
  const [a, b] = w.threads.map(x => x.id);
  assert.deepEqual(w.sent.map(m => m.thread), [a, b, a, b, a, b]);
  assert.doesNotMatch(w.sent[0].html, /first/, 'the topic has the name');
  assert.deepEqual(keys(w.sent[0]), ['Model', 'Mode', 'Stop']);
});
test('what is typed in a topic goes to its agent, whatever it answers, with pictures', async () => {
  const w = await topicWindow(), a = await w.withTopic('A'), b = await w.withTopic('B');
  w.say('to a', a);
  w.say('to b', b, { reply_to_message: { message_id: b, forum_topic_created: { name: 'x' } } });
  w.say('unknown', a, { reply_to_message: { message_id: 3 } });
  w.say('', b, { photo: [{ file_id: 'p', file_size: 10 }], caption: 'look' });
  await until('all', () => w.got.length === 4);
  assert.deepEqual(w.got.map(([id, m]) => [id, m.text]), [['A', 'to a'], ['B', 'to b'], ['A', 'unknown'], ['B', 'look']]);
  assert.deepEqual(w.got[3][1].images, [{ type: 'image/jpeg', data: Buffer.from('a picture').toString('base64') }]);
});
test('several pictures sent together stay in their topic', async () => {
  const w = await topicWindow(), a = await w.withTopic('A'), b = await w.withTopic('B');
  for (const id of ['p', 'q']) w.say('', a, { photo: [{ file_id: id, file_size: 10 }], media_group_id: 'g' });
  w.say('for b', b);
  await until('sent', () => w.got.length === 2);
  assert.deepEqual(w.got.map(([id, m]) => [id, m.images.length]), [['B', 0], ['A', 2]]);
});
test('in the main window a message asks for its chat, and its keys are those of the pool', async () => {
  const w = await topicWindow();
  await w.withTopic('A');
  w.say('for whom');
  const m = await w.wait(/Which chat is this for/);
  assert.equal(m.thread, null);
  w.press(m.reply_markup.inline_keyboard[1][0].callback_data, m);
  await until('sent', () => w.got.length);
  assert.deepEqual(w.got[0][0], 'B');
  w.say('/model');
  const n = await w.wait(/Do that in the topic of a chat/);
  assert.deepEqual([n.thread, keys(n)], [null, ['Pool']]);
});
test('what is said about a message is said in its topic', async () => {
  const w = await topicWindow({ sendToAgent: async () => { throw new Error('the proxy is off.'); } }), a = await w.withTopic('A');
  w.say('go', a);
  assert.equal((await w.wait(/Not sent: the proxy is off/)).thread, a);
  w.say('', a, { sticker: {} });
  assert.equal((await w.wait(/Only text and pictures/)).thread, a);
  w.telegram.alert('Quota is nearly out.');
  assert.equal((await w.wait(/nearly out/)).thread, null);
});
test('a topic that was deleted is made again', async () => {
  const w = await topicWindow(), a = await w.withTopic('A');
  w.trouble = (m, b) => (b.message_thread_id === a ? refuse(400, 'Bad Request: message thread not found') : null);
  w.answer('A', 'after that');
  const m = await w.wait(/after that/);
  assert.deepEqual([m.thread !== a, m.thread], [true, w.threads.at(-1).id]);
});
test('without a topic to be had it goes into the main window, with its name', async () => {
  const w = await topicWindow();
  w.trouble = m => (m === 'createForumTopic' ? refuse(400, 'Bad Request: not enough rights') : null);
  await w.telegram.notice(w.chats[0], 'Something.');
  assert.match((await w.wait(/Something/)).html, /shop · first/);
  w.answer('A', 'I am done');
  assert.match((await w.wait(/I am done/)).html, /shop · first.*I am done/);
  w.telegram.ask(w.chats[1], { tool: 'Bash', input: { command: 'ls' } });
  const asked = await w.wait(/Asks to/);
  assert.match(asked.html, /shop · second.*Asks to.*<details>/);
  assert.deepEqual(w.sent.map(m => m.thread), [null, null, null]);
});
test('a rich message that is refused comes the old way', async () => {
  const w = await topicWindow();
  w.trouble = m => (m === 'sendRichMessage' ? refuse(400, 'Bad Request: RICH_MESSAGE_INVALID') : null);
  w.answer('A', '**All** done');
  assert.equal((await w.wait(/done/)).text, '<b>All</b> done');
  const run = 'rm -rf x';
  w.telegram.ask(w.chats[0], { tool: 'Bash', input: { command: run } });
  const asked = await w.wait(/Asks to/);
  assert.deepEqual(asked.reply_markup.inline_keyboard.flat().map(b => b.text), ['Accept', 'Refuse', 'Details']);
});
test('what is refused after a disconnect is not kept for the next link', async () => {
  const w = await topicWindow();
  let refused;
  w.trouble = m => (m === 'sendRichMessage' ? new Promise(r => { refused = () => r(refuse(400, 'Bad Request: no')); }) : null);
  w.answer('A', 'from before');
  await until('on its way', () => refused);
  await w.telegram.disconnect();
  refused();
  await sleep(200);
  assert.deepEqual(w.sent, []);
  await w.telegram.connect(`123456789:${'B'.repeat(35)}`);
  w.trouble = () => null;
  w.say(`/start ${w.telegram.view().link.split('=')[1]}`);
  await w.wait(/Linked to Agent Pool/);
  assert.equal(w.find(/from before/), undefined);
});
test('a long one that is refused comes in full, in parts, in its topic', async () => {
  const w = await topicWindow();
  w.trouble = m => (m === 'sendRichMessage' ? refuse(400, 'Bad Request: RICH_MESSAGE_INVALID') : null);
  const words = Array.from({ length: 1200 }, (_, i) => `word${i}`), rows = '| a | b |\n|---|---|\n| one | two |';
  w.answer('A', `${words.map((x, i) => x + (i % 9 ? ' ' : '.\n\n')).join('')}\n\n${rows}\n\nShall I go on?`);
  await w.wait(/Shall I go on/);
  const got = w.sent.map(m => m.text).join('\n');
  for (const x of words) assert(got.includes(x), x);
  assert.match(got, /<b>one<\/b>\n {3}b: two/);
  assert.deepEqual([w.sent.length > 2, new Set(w.sent.map(m => m.thread)).size], [true, 1]);
});
test('what another chat says never lands in the topic that is answered in', async () => {
  const w = await topicWindow({ sendToAgent: async () => {
    w.answer('B', 'B is done');
    await w.telegram.ask(w.chats[1], { tool: 'Bash', input: { command: 'ls' } });
  } });
  const a = await w.withTopic('A');
  w.trouble = m => (m === 'createForumTopic' ? refuse(400, 'Bad Request: not enough rights') : null);
  w.say('go', a);
  for (const x of [/B is done/, /Asks to/]) {
    const m = await w.wait(x);
    assert.deepEqual([m.thread, /shop · second/.test(m.html)], [null, true]);
  }
});
test('a topic that is never there is not made again and again', async () => {
  const w = await topicWindow();
  w.trouble = (m, b) => (b.message_thread_id ? refuse(400, 'Bad Request: message thread not found') : null);
  w.answer('A', 'an answer');
  const m = await w.wait(/an answer/);
  assert.deepEqual([m.thread, /shop · first/.test(m.html), w.threads.length], [null, true, 2]);
  w.telegram.ask(w.chats[1], { tool: 'Bash', input: { command: 'ls' } });
  assert.deepEqual([(await w.wait(/Asks to/)).thread, w.threads.length], [null, 4]);
});
test('topics turned off while the app runs: it says so, and an old Stop key reaches no agent', async () => {
  const w = await topicWindow({ saved: { current: 'B' } });
  w.topics = false;
  await sleep(100);
  const real = Date.now, late = real() + 60_000;
  Date.now = () => late;
  w.trouble = m => (m === 'createForumTopic' ? refuse(400, 'Bad Request: the chat is not a forum') : null);
  w.answer('A', 'one', late);
  const m = await w.wait(/does not give each chat a topic/).finally(() => { Date.now = real; });
  assert(keys(m).includes('Chats'));
  w.say('Stop');
  await w.wait(/Nothing/);
  assert.deepEqual(w.got, []);
});
test('/clear asks again about a message that waits', async () => {
  const w = await topicWindow(), a = await w.withTopic('A'), waiting = () => w.sent.filter(m => /open on the computer/.test(m.html));
  w.telegram.offer(w.chats[0], { text: 'x', images: [] }, { open: true });
  await until('asked', () => waiting().length === 1);
  await sleep(50);
  w.say('/clear', a);
  await until('asked again', () => waiting().length === 2);
  w.press(waiting()[1].reply_markup.inline_keyboard[0][0].callback_data, waiting()[1]);
  await until('sent', () => w.got.length);
  assert.equal(w.got[0][0], 'A');
});
test('a reply to a message of another chat stays in its topic', async () => {
  const w = await topicWindow(), a = await w.withTopic('A');
  await w.withTopic('B');
  w.say('for a', a, { reply_to_message: { message_id: w.find(/begin B/).id } });
  await until('sent', () => w.got.length);
  assert.equal(w.got[0][0], 'A');
});
test('a request has colored buttons and its details in it, and closes', async () => {
  const w = await topicWindow(), run = 'rm -rf <x> && echo "ok"';
  const answered = w.telegram.ask(w.chats[1], { tool: 'Bash', input: { command: run } });
  const m = await w.wait(/Asks to/), [accept, no] = m.reply_markup.inline_keyboard.flat();
  assert.deepEqual([accept.style, no.style, m.reply_markup.inline_keyboard.length], ['success', 'danger', 1]);
  assert.match(m.html, /<details><summary>Details<\/summary><pre>rm -rf &lt;x&gt; &amp;&amp; echo "ok"<\/pre><\/details>/);
  assert.equal(m.thread, w.threads[0].id);
  w.press(accept.callback_data, m);
  assert.equal((await answered).hookSpecificOutput.decision.behavior, 'allow');
  await until('closed', () => /Accepted/.test(m.html));
});
test('/clear removes the topic of its chat alone, and not while something is asked in it', async () => {
  const w = await topicWindow(), a = await w.withTopic('A');
  const deleted = () => w.calls.filter(([m]) => /^delete/.test(m));
  w.say('/clear');
  await w.wait(/Send \/clear in the topic/);
  w.telegram.ask(w.chats[0], { tool: 'Bash', input: { command: 'ls' } });
  const m = await w.wait(/Asks to/);
  w.say('/clear', a);
  await w.wait(/waits for an answer/);
  assert.deepEqual(deleted(), []);
  w.press(m.reply_markup.inline_keyboard[0][1].callback_data, m);
  await until('closed', () => /Refused/.test(m.html));
  w.say('/clear', a);
  await until('removed', () => deleted().length);
  assert.deepEqual(deleted(), [['deleteForumTopic', { chat_id: 42, message_thread_id: a }]]);
  await sleep(50);
  w.answer('A', 'and on');
  assert.notEqual((await w.wait(/and on/)).thread, a);
});
test('a stranger\'s message and one of Telegram itself reach nobody', async () => {
  const w = await topicWindow(), a = await w.withTopic('A'), n = w.sent.length;
  w.say('hello', a, { chat: { id: 7, type: 'private' } });
  w.say('', a, { pinned_message: { message_id: 1 } });
  w.say('', a, { forum_topic_edited: { name: 'x' } });
  w.say('mine', a);
  await until('mine', () => w.got.length);
  assert.deepEqual([w.got.map(([, m]) => m.text), w.sent.length], [['mine'], n]);
});
test('topics that Telegram allows after an update are taken up, with the new commands', async () => {
  const w = await topicWindow({ saved: { topicMode: false, current: 'A' } });
  await w.wait(/Each chat gets a topic of its own/);
  const commands = w.calls.filter(([m]) => m === 'setMyCommands').at(-1)[1].commands.map(c => c.command);
  assert.deepEqual(commands, ['model', 'mode', 'stop', 'clear', 'pool', 'accounts', 'proxy', 'settings']);
});
