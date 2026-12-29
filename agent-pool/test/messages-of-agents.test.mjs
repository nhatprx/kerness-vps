// What other agents send into a chat is not the user's: Telegram must not show it as typed on the computer.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createTyped, readUser } from '../src/server/user-lines.mjs';

const REPORT = '<agent-message from="a1b2c3">\n[Subagent hand-back] The text below is the final report of a subagent.\n  All done.\n</agent-message>';
const NOTE = '<cross-session-message from="uds:/tmp/1.sock" from-name="Other chat">\nAre you at work here?\n</cross-session-message>';
const line = o => JSON.stringify({ timestamp: '2026-01-02T03:04:05.000Z', ...o });
const queue = (operation, content) => line({ type: 'queue-operation', operation, ...(content ? { content } : {}) });
const user = (content, kind, more) => line({ type: 'user', origin: { kind }, message: { role: 'user', content }, ...more });

/** What the user is said to have typed, in a transcript of these lines. */
function typed(...lines) {
  const said = [], chat = createTyped(u => said.push(u.text));
  for (const l of lines) chat.line(l, readUser('claude', l), false);
  chat.settle();
  return said;
}

test('the report of a subagent and a message of another session are not shown as typed', () => {
  for (const text of [REPORT, NOTE, `Another Claude session sent a message:\n${REPORT}`]) {
    assert.deepEqual(typed(queue('enqueue', text)), [], 'while the agent is at work');
    assert.deepEqual(typed(queue('enqueue', text), queue('dequeue'), user(text, 'peer', { isMeta: true })), [], 'while it is idle');
  }
});

test('what the user types is still shown, once, before and after such a message', () => {
  assert.deepEqual(typed(queue('enqueue', 'Go on'), queue('enqueue', REPORT), queue('enqueue', 'And test it'),
    user('Go on\nAnd test it', 'human')), ['Go on', 'And test it']);
  const asks = 'Why does the bot show <agent-message from="x"> to me?';
  assert.deepEqual(typed(queue('enqueue', asks)), [asks], 'words about it are the user\'s own');
});
