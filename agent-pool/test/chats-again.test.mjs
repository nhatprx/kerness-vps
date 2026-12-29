// Chats that come back after the proxy forgot them: found by their transcript, whatever else is looked at meanwhile, and
// nothing old is reported again.
import assert from 'node:assert/strict';
import { appendFileSync, mkdirSync } from 'node:fs';
import { join } from 'node:path';
import { test } from 'node:test';
import { createChats } from '../src/server/chats.mjs';
import { throwawayFolder } from './support/cleanup.mjs';

const A = '11111111-1111-4111-8111-111111111111', B = '22222222-2222-4222-8222-222222222222';
const sleep = ms => new Promise(done => { setTimeout(done, ms); });

function world() {
  const claude = throwawayFolder(), folder = join(claude, 'projects', 'p');
  mkdirSync(folder, { recursive: true });
  process.env.CLAUDE_CONFIG_DIR = claude;
  process.env.CODEX_HOME = join(claude, 'codex');
  const w = { sessions: [], answers: [] };
  w.says = (id, text) => appendFileSync(join(folder, `${id}.jsonl`), `${JSON.stringify({
    type: 'assistant', entrypoint: 'claude-vscode', cwd: claude, timestamp: new Date().toISOString(),
    message: { stop_reason: 'end_turn', content: [{ type: 'text', text }] },
  })}\n`);
  w.chats = createChats({
    getSessions: async () => {
      const { sessions } = w;
      await sleep(50);
      return sessions;
    },
    onAnswer: (chat, a) => { w.answers.push(a.text); },
  });
  return w;
}

test('a chat is found again also while others look, one after the other', async () => {
  const w = world();
  w.says(A, 'one');
  const others = w.chats.scan().then(w.chats.scan);
  await w.chats.recall(A);
  assert.equal(w.chats.get(A)?.id, A);
  await others;
});

test('two chats are found again during the same look', async () => {
  const w = world(), look = w.chats.scan();
  w.says(A, 'one');
  w.says(B, 'two');
  await Promise.all([A, B].map(async id => {
    await w.chats.recall(id);
    assert.equal(w.chats.get(id)?.id, id);
  }));
  assert.deepEqual(w.chats.list().map(c => c.id).sort(), [A, B]);
  await look;
});

test('a chat that comes back after days has only what is new reported', async t => {
  const w = world(), real = Date.now;
  w.says(A, 'old');
  w.sessions = [{ session: A, active: true, lastSeen: Date.now() }];
  await w.chats.scan();
  w.sessions = [];
  t.mock.method(Date, 'now', () => real() + 3 * 24 * 3600_000);
  await w.chats.scan();
  assert.equal(w.chats.list().length, 0);
  await w.chats.recall(A);
  w.says(A, 'new');
  await w.chats.scan();
  assert.deepEqual(w.answers, ['old', 'new']);
});
