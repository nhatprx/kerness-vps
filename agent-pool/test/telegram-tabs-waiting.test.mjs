// What is done with the messages kept for a chat while it is being opened again.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createTabs } from '../src/server/telegram-tabs.mjs';

const ID = '11111111-1111-4111-8111-111111111111', OTHER = '22222222-2222-4222-8222-222222222222';
const never = () => new Promise(() => {});

/** createTabs() with fakes and a clock of the test's own, so that its looks happen when the test says. */
function tabsOf(t, step, { possible = true, over = async () => {} } = {}) {
  t.mock.timers.enable({ apis: ['Date', 'setInterval'], now: 1_000_000 });
  const kept = new Map(), routes = new Set(), seen = { notices: [], ready: [], over: [], steps: 0, state: 'open', phase: null };
  const tabs = createTabs({
    routes,
    openChats: { state: async () => seen.state },
    waiting: { has: id => kept.has(id), keep: (id, msg) => kept.set(id, [...kept.get(id) ?? [], msg]) },
    reopen: {
      possible,
      phase: () => seen.phase,
      step: async chat => {
        seen.steps++;
        return step(chat);
      },
      over: async id => {
        seen.over.push(id);
        await over(id);
        seen.phase = null;             // nothing is asked any more
      },
    },
    ready: chat => seen.ready.push(chat.id),
    notice: (chat, text, id) => seen.notices.push([text, id]),
  });
  async function looks(times) {
    for (let i = 0; i < times; i++) {
      t.mock.timers.tick(2000);
      for (let j = 0; j < 10; j++) await new Promise(done => { setImmediate(done); });
    }
  }
  return { tabs, routes, seen, looks, chat: { id: ID } };
}
const texts = seen => seen.notices.map(([text]) => text);

test('a chat that cannot be opened again by itself: told to do it by hand, once only', async t => {
  const { tabs, seen, looks, chat } = tabsOf(t, () => false);
  tabs.keep(chat, { text: 'one' });
  await looks(8);
  assert.equal(seen.notices.length, 2);
  assert.match(texts(seen)[0], /opened there once more/);
  assert.match(texts(seen)[0], /Text typed there and not sent is lost\.$/);
  assert.match(texts(seen)[1], /could not be opened again by itself.*Reload Window/s);
  assert.deepEqual(seen.notices.map(([, id]) => id), [ID, ID]);
  assert.equal(seen.steps, 1, 'not tried again');
  assert.deepEqual([tabs.has(ID), seen.ready], [true, []]);
});

test('a second message is kept too, and both go once the chat can be written to', async t => {
  const { tabs, routes, seen, looks, chat } = tabsOf(t, () => true);
  tabs.keep(chat, { text: 'one' });
  await looks(2);
  tabs.keep(chat, { text: 'two' });
  assert.match(texts(seen)[1], /^Kept too/);
  await looks(2);
  assert.deepEqual([seen.steps, seen.ready, seen.over], [4, [], []]);
  routes.add(ID);
  await looks(3);
  assert.deepEqual([seen.ready, seen.over, tabs.has(ID)], [[ID], [ID], false]);
  assert.equal(seen.notices.length, 2);
});

test('where it cannot be opened by itself at all, that is not promised first', async t => {
  const { tabs, seen, looks, chat } = tabsOf(t, () => true, { possible: false });
  tabs.keep(chat, { text: 'one' });
  await looks(3);
  assert.deepEqual([seen.notices.length, seen.steps], [1, 0]);
  assert.match(texts(seen)[0], /Reload Window/);
});

test('after five minutes the user is told what it waits for, once', async t => {
  const { tabs, seen, looks, chat } = tabsOf(t, () => true);
  tabs.keep(chat, { text: 'one' });
  await looks(149);
  assert.equal(seen.notices.length, 1);
  await looks(10);
  assert.equal(seen.notices.length, 2);
  assert.match(texts(seen)[1], /^Still kept/);
});

test('a step that fails counts as one that will not work', async t => {
  const { tabs, seen, looks, chat } = tabsOf(t, () => { throw new Error('disk full'); });
  tabs.keep(chat, { text: 'one' });
  await looks(3);
  assert.equal(seen.steps, 1);
  assert.match(texts(seen)[1], /could not be opened again by itself/);
});

test('a chat that is open nowhere for 10 s gets its messages', async t => {
  const { tabs, seen, looks, chat } = tabsOf(t, () => true);
  seen.state = 'closed';
  tabs.keep(chat, { text: 'one' });
  await looks(5);
  assert.deepEqual(seen.ready, []);
  await looks(1);
  assert.deepEqual([seen.ready, seen.over, seen.steps], [[ID], [ID], 0]);
});

test('while it is asked for, a route does not count yet, and the answer is looked at', async t => {
  const { tabs, routes, seen, looks, chat } = tabsOf(t, () => true);
  seen.phase = 'asked';
  routes.add(ID);
  tabs.keep(chat, { text: 'one' });
  await looks(3);
  assert.deepEqual([seen.steps, seen.ready, tabs.has(ID)], [3, [], true]);
  seen.phase = null;
  await looks(1);
  assert.deepEqual(seen.ready, [ID]);
});

test('while it is being opened, a chat that is closed is not counted as closed', async t => {
  const { tabs, seen, looks, chat } = tabsOf(t, () => true);
  seen.phase = 'opening';
  seen.state = 'closed';
  tabs.keep(chat, { text: 'one' });
  await looks(10);
  assert.deepEqual([seen.ready, tabs.has(ID)], [[], true]);
  seen.phase = null;
  await looks(5);
  assert.deepEqual(seen.ready, [], 'the 10 s start only now');
  await looks(1);
  assert.deepEqual(seen.ready, [ID]);
});

test('what is kept goes at once, before the question is taken back', async t => {
  const { tabs, routes, seen, looks, chat } = tabsOf(t, () => true, { over: never });
  routes.add(ID);
  tabs.keep(chat, { text: 'one' });
  await looks(1);
  assert.deepEqual([seen.ready, seen.over, tabs.has(ID)], [[ID], [ID], false]);
});

test('a chat whose step hangs does not hold up another one', async t => {
  const { tabs, routes, seen, looks, chat } = tabsOf(t, asked => asked.id !== ID || never());
  tabs.keep(chat, { text: 'one' });
  tabs.keep({ id: OTHER }, { text: 'two' });
  await looks(1);
  routes.add(OTHER);
  await looks(3);
  assert.deepEqual(seen.ready, [OTHER]);
});

test('a chat whose question cannot be taken back does not hold up another one', async t => {
  const { tabs, routes, seen, looks, chat } = tabsOf(t, () => true, { over: id => id === ID && never() });
  routes.add(ID);
  tabs.keep(chat, { text: 'one' });
  await looks(1);
  tabs.keep({ id: OTHER }, { text: 'two' });
  routes.add(OTHER);
  await looks(3);
  assert.deepEqual(seen.ready, [ID, OTHER]);
});

test('a step that fails after it has asked does not keep the messages for ever', async t => {
  const fail = () => {
    seen.phase = 'asked';        // as createReopen() is left when the question cannot be put down
    throw new Error('disk full');
  };
  const { tabs, routes, seen, looks, chat } = tabsOf(t, fail);
  tabs.keep(chat, { text: 'one' });
  await looks(2);
  assert.match(texts(seen)[1], /Reload Window/);
  routes.add(ID);                // the user did as told
  await looks(30);
  assert.deepEqual(seen.ready, [ID]);
});

test('a chat that may still be open is not taken for closed, however long that cannot be told', async t => {
  const { tabs, seen, looks, chat } = tabsOf(t, () => true);
  tabs.keep(chat, { text: 'one' });
  seen.state = 'closed';
  await looks(3);
  seen.state = 'unsure';
  await looks(20);
  assert.deepEqual([seen.ready, seen.steps, tabs.has(ID)], [[], 0, true]);
  seen.state = 'closed';
  await looks(5);
  assert.deepEqual(seen.ready, [], 'the ten seconds begin anew');
  await looks(2);
  assert.deepEqual(seen.ready, [ID]);
});
