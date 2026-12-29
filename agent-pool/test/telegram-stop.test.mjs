// /stop in Telegram: stops the agent of the chat that is open there.
import assert from 'node:assert/strict';
import { test } from 'node:test';
import {
  CHAT, agent, clear, fake, find, openChat, say, seconds, tg, until, write,
  sleep,
} from './support/telegram-window.mjs';

test('/stop: stops the open chat, and says so when there is nothing to stop', async () => {
  await tg.setOptions({ control: false });
  await say('/stop', /Writing to agents is off/);
  await tg.setOptions({ control: true });
  await say('/stop', /Open a chat first/);
  await openChat();
  assert.deepEqual(agent.cancelled, []);
  await say('/stop', /Nothing seems to be running/);
  agent.turns = [{ user: 'Do it', at: Date.now() }];
  await say('/stop', /Stopping/);
  assert.deepEqual(agent.cancelled, [CHAT.id, CHAT.id]);
  agent.open = false;
  await say('/stop', /cannot reach it, such as in a terminal/);
  agent.cancelled.pop();
  write('/stop', { date: seconds() - 600 });
  await until('the refusal', () => find(/nothing was stopped/));
  assert.equal(agent.cancelled.length, 2);
  await say('/off', /To stop the sounds/);
  assert(fake.calls.find(c => c.method === 'setMyCommands').b.commands.some(c => c.command === 'stop'));
  assert.match((await clear()).text, /still at work: \/stop stops it/);
  agent.turns = [{ user: 'Do it', answer: 'Done', at: Date.now() }];
  await clear(/go on as before\.$/);
});

test('/stop stops also when the chat cannot be read', async () => {
  await openChat();
  agent.talk = async () => { throw new Error('ENOENT'); };
  await say('/stop', /stopped now/);
  assert.deepEqual(agent.cancelled, [CHAT.id]);
});

test('an agent that has ended is not called at work', async () => {
  await openChat();
  agent.open = false;
  tg.sending(CHAT.id, null);
  tg.runEnded(CHAT.id, Date.now());
  await say('/stop', /Nothing is running/);
  await tg.setFollow({ id: CHAT.id, on: false });
  tg.said(CHAT, { text: 'typed on the computer', parts: ['typed on the computer'], at: Date.now() });
  tg.answer(CHAT, { text: 'Done', at: Date.now() });
  await say('/stop', /Nothing is running/);
  assert.doesNotMatch((await clear()).text, /at work/);
});

test('the end of a run leaves what went into the editor at work, until the editor is closed', async () => {
  await openChat();
  agent.open = false;
  tg.sending(CHAT.id, null);
  tg.sending(CHAT.id, { text: 'Do it' });
  tg.runOver(CHAT.id, Date.now());
  tg.runEnded(CHAT.id, Date.now());
  await say('/stop', /at work where/);
  assert.equal(tg.editorClosed(CHAT.id, Date.now()), 1);
  await say('/stop', /Nothing is running/);
});

test('what waited for a stopped agent is dropped, and that is said', async () => {
  await openChat();
  agent.waiting = ['one', 'two'];
  tg.sending(CHAT.id, { text: 'Do it' });
  await say('/stop', /Stopping… 2 messages that were waiting were not sent\./);
  agent.waiting = ['one'];
  await say('/stop', /Stopping… 1 message that was waiting was not sent\./);
});

test('a turn from before the end of a run is not called unanswered', async () => {
  await openChat();
  agent.open = false;
  const at = Date.now() - 1000;
  agent.turns = [{ user: 'Do it', at }];
  tg.runEnded(CHAT.id, Date.now());
  tg.step(CHAT, { at, text: 'Read a file' });      // read from the transcript after the end
  await say('/stop', /Nothing is running/);
  assert.doesNotMatch((await clear()).text, /at work/);
  agent.turns.push({ user: 'More', at: Date.now() + 1 });
  await say('/stop', /at work where/);
});

test('an answer from before the last message does not end the work on it', async () => {
  await openChat();
  tg.sending(CHAT.id, { text: 'More' });
  tg.answer(CHAT, { text: 'Done with the first', at: Date.now() - 5000 });
  await say('/stop', /Stopping/);
});

test('a message that did not get there leaves the agent as it was', async () => {
  await openChat();
  tg.sending(CHAT.id, { text: 'Do it' })();
  await say('/stop', /Nothing seems to be running/);
  tg.sending(CHAT.id, { text: 'Do it' });
  await sleep(5);
  tg.sending(CHAT.id, { text: 'More' })();
  await say('/stop', /Stopping/);
});
