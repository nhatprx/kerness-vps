// An answer shown while it is written, and the pinned quota.
import assert from 'node:assert/strict';
import { after, test } from 'node:test';
import { sleep, stopAll, until } from './support/telegram-rig.mjs';
import { createPinned } from '../src/server/telegram-pinned.mjs';
import { refuse, topicWindow } from './support/topic-window.mjs';

after(stopAll);
const soon = () => Date.now() + 1;

test('steps, then words as they come, then the answer with no draft after it', async () => {
  const w = await topicWindow(), a = await w.withTopic('A'), [chat] = w.chats;
  w.telegram.said(chat, { at: Date.now() - 40_000, parts: ['go'], text: 'go' });
  w.telegram.step(chat, { text: 'Read the file', at: soon() });
  await until('the step', () => w.drafts().some(b => /<tg-thinking>Read the file</.test(b.rich_message.html)));
  w.telegram.words('A', 'gone', true);
  w.telegram.words('A', 'Half a **sen', true);
  w.telegram.words('A', 'tence');
  await until('the words', () => w.drafts().some(b => /<p>Half a sentence<\/p>/.test(b.rich_message.html)));
  const last = w.drafts().at(-1);
  assert.deepEqual([last.message_thread_id, last.can_stop, new Set(w.drafts().map(b => b.draft_id)).size], [a, true, 1]);
  w.telegram.words('A', ' more');
  w.answer('A', 'Half a **sentence** more', soon());
  await w.wait(/<b>sentence<\/b> more.*<footer>Finished, 4\ds/);
  w.telegram.words('A', 'late');
  const n = w.drafts().length;
  await sleep(1600);
  assert.equal(w.drafts().length, n);
});
test('an answer waits for a draft that is on its way', async () => {
  const w = await topicWindow(), [chat] = w.chats;
  await w.withTopic('A');
  let let_go;
  w.trouble = m => (m === 'sendRichMessageDraft' ? new Promise(r => { let_go = () => r(null); }) : null);
  w.telegram.step(chat, { text: 'Read', at: soon() });
  await until('on its way', () => let_go);
  w.answer('A', 'the end', soon());
  await sleep(200);
  assert.equal(w.find(/the end/), undefined);
  w.telegram.notice(chat, 'What comes after.');
  let_go();
  assert((await w.wait(/the end/)).id < (await w.wait(/comes after/)).id);
});
test('what was written on the way stands folded in the answer', async () => {
  const w = await topicWindow(), [chat] = w.chats;
  w.telegram.step(chat, { text: 'I look', full: 'I look at **it** first.', at: soon() });
  w.answer('A', 'Done.', soon() + 1);
  assert.match((await w.wait(/Done/)).html, /<details><summary>On the way<\/summary><p>I look at <b>it<\/b> first\.<\/p><\/details>/);
});
test('the button on a draft stops its agent, but not once that draft is over', async () => {
  const w = await topicWindow(), a = await w.withTopic('A'), [chat] = w.chats;
  w.stop(a, 1);
  await w.wait(/nothing was stopped/);
  w.telegram.step(chat, { text: 'Read', at: soon() });
  await until('a draft', () => w.drafts().length);
  w.stop(12345, w.drafts()[0].draft_id);
  w.stop(a, w.drafts()[0].draft_id);
  await w.wait(/Stopping/);
  assert.deepEqual(w.cancelled, ['A']);
});
test('where drafts are refused, that it works is said in a message, once', async () => {
  const w = await topicWindow(), [chat] = w.chats;
  await w.withTopic('A');
  w.telegram.sending('A', { text: 'go' });
  w.trouble = m => (m === 'sendRichMessageDraft' ? refuse(400, 'Bad Request: no drafts here') : null);
  assert.equal(w.telegram.notice(chat, 'Working on it.', 'A'), null);
  assert.equal((await w.wait(/Working on it/)).reply_markup.inline_keyboard[0][0].text, 'Stop');
  for (let i = 0; i < 6; i++) {
    w.telegram.step(chat, { text: `Step ${i}`, at: soon() + i });
    await sleep(700);
  }
  assert.deepEqual([w.drafts().length, w.sent.filter(m => /Working on it/.test(m.html)).length], [3, 1]);
});
test('a first draft refused after the answer is there says nothing more', async () => {
  const w = await topicWindow(), [chat] = w.chats;
  await w.withTopic('A');
  let refused;
  w.trouble = m => (m === 'sendRichMessageDraft' ? new Promise(r => { refused = () => r(refuse(400, 'Bad Request: no')); }) : null);
  w.telegram.sending('A', { text: 'go' });
  w.telegram.notice(chat, 'Working on it.', 'A');
  await until('on its way', () => refused);
  w.answer('A', 'the end', soon());
  refused();
  await w.wait(/the end/);
  await sleep(200);
  assert.equal(w.find(/Working on it/), undefined);
});
test('an agent that was not heard of for long has no drafts, until it goes on', async t => {
  const w = await topicWindow(), [chat] = w.chats, real = Date.now;
  await w.withTopic('A');
  w.telegram.step(chat, { text: 'Read', at: soon() });
  await until('a draft', () => w.drafts().length);
  t.after(() => { Date.now = real; });
  Date.now = () => real() + 3_600_000;
  const n = w.drafts().length;
  await sleep(700);
  assert.equal(w.drafts().length, n);
  w.telegram.step(chat, { text: 'Back again', at: soon() });
  await until('it goes on', () => w.drafts().some(b => /Back again/.test(b.rich_message.html)));
});
test('drafts rest while Telegram asks to, and stop where it does not know them', async () => {
  const w = await topicWindow(), [chat] = w.chats;
  await w.withTopic('A');
  w.trouble = m => (m === 'sendRichMessageDraft' ? refuse(429, 'Too Many Requests', { retry_after: 60 }) : null);
  for (let i = 0; i < 3; i++) {
    w.telegram.step(chat, { text: `Step ${i}`, at: soon() + i });
    await sleep(700);
  }
  assert.equal(w.drafts().length, 1);
  w.answer('A', 'still answered', soon() + 9);
  await w.wait(/still answered/);
});
test('a chat without a topic, or a muted one, has no drafts', async () => {
  const w = await topicWindow({ saved: { mute: ['B'] } });
  w.telegram.words('A', 'x', true);
  w.telegram.words('B', 'x', true);
  await sleep(700);
  assert.deepEqual([w.drafts(), w.threads], [[], []]);
});

const account = (name, more) => ({ name, type: 'oauth', provider: 'anthropic', live: { active: true, status: 'active' }, quotaSource: 'live',
  quota: { h5: 0.4, d7: 0.2, h5Reset: Date.now() + 9e6, d7Reset: Date.now() + 9e7 }, ...more });
test('the quota is pinned once linked with topics, in the main window and without buttons', async () => {
  const w = await topicWindow({ topics: true, saved: { topicMode: false } });
  const at = account('max'), pinned = () => w.sent.filter(m => /max/.test(m.html));
  w.overview = { up: true, accounts: [at], settings: { threshold: 98 }, stopped: [] };
  await until('pinned', () => w.pinned);
  assert.deepEqual([pinned().length, pinned()[0].thread, pinned()[0].reply_markup], [1, null, undefined]);
  assert.match(pinned()[0].html, /60%/);
});

/** The part alone, with a Telegram that has one pinned message. */
function pinning() {
  const p = { calls: [], pinned: null, there: new Set(), overview: { accounts: [account('max')], settings: {}, stopped: [] }, topics: true };
  const methods = {
    sendRichMessage: () => ({ message_id: [...p.there.add(p.there.size + 1)].at(-1) }),
    editMessageText(b) { if (!p.there.has(b.message_id)) throw Object.assign(new Error('Bad Request: message to edit not found'), { code: 400 }); },
    pinChatMessage(b) { p.pinned = b.message_id; },
    getChat: () => (p.pinned ? { pinned_message: { message_id: p.pinned } } : {}),
  };
  const link = {
    cfg: { chatId: 42, pinned: null }, save: async x => { Object.assign(link.cfg, x); },
    async call(method, b) {
      p.calls.push(method);
      if (p.trouble) throw p.trouble;
      if (p.noPin && method === 'pinChatMessage') throw Object.assign(new Error('Bad Gateway'), { code: 502 });
      return methods[method](b);
    },
  };
  Object.assign(p, { link, ...createPinned({ link, topics: { on: () => p.topics }, overview: async () => p.overview }) });
  p.look = async () => {
    p.calls = [];
    await p.keep();
    return p.calls;
  };
  return p;
}
test('the pinned quota: changed only with the figures, pinned again, sent again', async () => {
  const p = pinning();
  assert.deepEqual(await p.look(), ['sendRichMessage', 'pinChatMessage', 'getChat'].slice(0, 2));
  assert.deepEqual(await p.look(), ['getChat'], 'the same figures');
  p.overview.accounts = [account('max', { quota: { h5: 0.9, d7: 0.2 } })];
  assert.deepEqual(await p.look(), ['editMessageText', 'getChat']);
  p.pinned = 77;
  assert.deepEqual(await p.look(), ['getChat', 'pinChatMessage']);
  assert.equal(p.pinned, 1);
  p.pinned = 78;
  p.noPin = true;
  await p.look();
  p.noPin = false;
  assert.deepEqual(await p.look(), ['getChat', 'pinChatMessage'], 'what failed is tried again');
  p.pinned = 78;                     // pinned later by the user: Telegram goes on naming that one
  assert.deepEqual(await p.look(), ['getChat']);
  p.pinned = null;
  assert.deepEqual(await p.look(), ['getChat', 'pinChatMessage']);
  p.there = new Set([5]);
  p.overview.accounts = [account('max')];
  assert.deepEqual(await p.look(), ['editMessageText', 'sendRichMessage', 'pinChatMessage']);
  p.trouble = Object.assign(new Error('Too Many Requests'), { code: 429, retryAfter: 60 });
  await p.look();
  assert.deepEqual(await p.look(), [], 'it waits');
});
test('the time of unchanged figures is renewed within a minute', async t => {
  const p = pinning(), real = Date.now;
  await p.look();
  t.after(() => { Date.now = real; });
  Date.now = () => real() + 46_000;
  assert.deepEqual(await p.look(), ['editMessageText', 'getChat']);
});
test('without topics or accounts nothing is pinned', async () => {
  const p = pinning();
  p.overview.accounts = [];
  assert.deepEqual(await p.look(), []);
  p.topics = false;
  assert.deepEqual(await p.look(), []);
});
