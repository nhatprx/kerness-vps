// A bot that is not linked yet: it says that its link has to be used, and nothing else.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { apiWorld } from './support/api-world.mjs';
import { fakeTelegram, OWNER, TOKEN } from './support/fake-telegram.mjs';
import { createUnlinked } from '../src/server/telegram-unlinked.mjs';

const HINT = 'This bot is not linked yet. Open it with the link shown in Agent Pool: Settings > Telegram.';

test('a chat without the code is told to use the link, groups are not, and once linked nobody is', async () => {
  const tg = await fakeTelegram();
  let w;
  try {
    w = await apiWorld({ telegram: tg.url });
    const link = async () => (await w.get('/api/telegram')).body.link;
    const sent = () => tg.calls.filter(([method]) => method === 'sendMessage').map(([, body]) => body);
    await w.post('/api/telegram/connect', { token: TOKEN });
    const first = await link(), code = first.split('=')[1];
    tg.say(`/start ${code}`, null, { chat: { id: -5, type: 'group' } });
    tg.say('/start', null, { chat: { id: -6, type: 'supergroup' } });
    tg.say('/start');
    tg.say('/start');
    tg.say(`/start ${'0'.repeat(24)}`, null, {}, 43);
    tg.say('hello', null, {}, 44);
    tg.say(undefined, null, { photo: [{}] }, 45);
    await w.until('the answers', () => sent().length >= 3);
    assert.equal(await link(), first, 'still not linked, and the code is the same');
    tg.say(`/start ${code}`);
    await w.until('linked', () => tg.find(/Linked to Agent Pool/));
    assert.deepEqual(sent().slice(0, 3), [OWNER, 43, 44].map(chat => ({ chat_id: chat, text: HINT })));
    assert.equal(w.stored('telegram.json').chatId, OWNER);

    const before = sent().length;
    tg.say(`/start ${code}`, null, {}, 46);
    tg.say('/start', null, {}, 47);
    await w.post('/api/telegram/test', {});
    await w.until('a later message', () => tg.find(/Test message/));
    tg.say('/chats');
    await w.until('both were read', () => sent().length > before + 1);
    assert(sent().slice(before).every(m => m.chat_id === OWNER), 'the code works once, and others hear nothing');
  } finally {
    await w?.close();
    tg.close();
  }
});

function unlinked() {
  let time = 0;
  const sent = [];
  const { answer } = createUnlinked({
    now: () => time,
    async call(method, body) {
      sent.push(body.chat_id);
      throw new Error('Could not reach Telegram.');
    },
  });
  return { sent, say: id => answer({ chat: { id, type: 'private' }, text: 'x' }), wait: ms => { time += ms; } };
}

test('each chat is answered once a minute', () => {
  const { sent, say, wait } = unlinked();
  say(1);
  wait(59_999);
  say(1);
  assert.deepEqual(sent, [1]);
  wait(1);
  say(1);
  assert.deepEqual(sent, [1, 1]);
});

test('with a hundred chats in a minute the others wait, and none is answered twice', () => {
  const { sent, say, wait } = unlinked();
  for (let id = 1; id <= 150; id++) say(id);
  say(1);
  assert.deepEqual(sent, Array.from({ length: 100 }, (_, i) => i + 1));
  wait(60_000);
  say(150);
  assert.equal(sent.at(-1), 150);
});
