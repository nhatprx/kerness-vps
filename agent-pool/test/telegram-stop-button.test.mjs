// The Stop button under a message in Telegram, and text that a cut would leave with half an emoji.
import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { test } from 'node:test';
import { CHAT, agent, fake, find, openChat, refuse, say, sleep, tap, tg, until } from './support/telegram-window.mjs';

const { split } = await import('../src/server/telegram.mjs');      // after the made-up Telegram: its address is read when this loads
const STOP = `x:${createHash('sha256').update(CHAT.id).digest('hex').slice(0, 12)}`;
const answers = () => fake.calls.filter(c => c.method === 'answerCallbackQuery').map(c => c.b.text);

test('pressed in time, it stops the agent, and says what was dropped', async () => {
  await openChat();
  tap(1, STOP);
  await until('it is stopped', () => agent.cancelled.length);
  assert.deepEqual([agent.cancelled, answers().at(-1)], [[CHAT.id], 'Stopping…']);
  agent.waiting = ['one'];
  tap(1, STOP);
  await until('the note', () => find(/^1 message that was waiting was not sent\.$/));
  agent.open = false;
  tap(1, STOP);
  await until('the note', () => find(/^It is not running any more\.$/));
});

test('pressed while the app was off, it stops nothing, and says so', async () => {
  await openChat();
  fake.trouble = method => (method === 'answerCallbackQuery'
    ? refuse(400, 'Bad Request: query is too old and response timeout expired or query ID is invalid') : null);
  tap(1, STOP);
  await until('the note', () => find(/^That tap came in too late, so nothing was done\./));
  assert.deepEqual(agent.cancelled, []);
});

test('with writing to agents off, it stops nothing', async () => {
  await tg.setOptions({ control: false });
  tap(1, STOP);
  await until('the answer', () => answers().length);
  await sleep(100);
  assert.match(answers()[0], /Writing to agents is off/);
  assert.deepEqual(agent.cancelled, []);
});

test('no message goes out with half an emoji', async () => {
  const emoji = String.fromCodePoint(0x1F600);
  await openChat();
  agent.turns = [{ user: 'Do it', answer: `a${emoji.repeat(3000)}`, at: Date.now() }];
  CHAT.title = `${'x'.repeat(59)}${emoji}`;
  try {
    await say('/chats', /./);
    await openChat();
  } finally { CHAT.title = 'Fix login'; }
  const sent = fake.calls.flatMap(c => JSON.stringify(c.b));
  assert(sent.some(text => text.includes(emoji)));
  assert(!sent.some(text => /\\ud[89a-f]/i.test(text)), 'JSON escapes the halves that were left');
  const parts = split(`a${emoji.repeat(3000)}`);
  assert(parts.length > 1 && parts.every(p => p.isWellFormed()), 'a cut goes beside an emoji');
  assert.equal(parts.join(''), `a${emoji.repeat(3000)}`);
});
