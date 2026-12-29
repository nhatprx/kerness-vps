// The title a chat has now, as read from its transcript.
import { after, test } from 'node:test';
import assert from 'node:assert/strict';
import { writeFile } from 'node:fs/promises';
import { join } from 'node:path';
import { titlesOf } from '../src/server/chat-titles.mjs';
import { stopAll, throwawayFolder } from './support/cleanup.mjs';

after(stopAll);
const line = (type, more) => JSON.stringify({ type, ...more });
async function title(...lines) {
  const file = join(throwawayFolder(), 'chat.jsonl');
  await writeFile(file, `${lines.join('\n')}\n`);
  return (await titlesOf(file)).join(' | ');
}

const asked = lastPrompt => line('last-prompt', { lastPrompt });
const given = aiTitle => line('ai-title', { aiTitle });
const own = customTitle => line('custom-title', { customTitle });

test("the user's own title wins, also over one that was given later", async () => {
  const user = line('user', { message: { content: 'hello' } });
  assert.equal(await title(asked('first question'), given('Model name'), user, own('My name'), given('Newer name')), 'My name');
  assert.equal(await title(own('Earlier'), own('Later')), 'Later');
});

test('without one, the last title that was given', async () => {
  assert.equal(await title(asked('first question'), given('Model name'), given('Newer name')), 'Newer name');
});

test('without any, all that was asked, and nothing when there is nothing', async () => {
  const all = [asked('first question'), asked('second question'), asked('third question')];
  assert.equal(await title(...all), 'first question | second question | third question');
  assert.equal(await title(asked(''), asked('second question')), 'second question', 'an empty one is not the first');
  assert.equal(await title(line('user', { message: { content: 'hello' } })), '');
});

test('broken lines, very long lines and empty names are left out', async () => {
  assert.equal(await title(
    own('Kept'),
    '{"type":"custom-title","customTitle":"cut off',
    'null "type":"ai-title"',
    own('x'.repeat(100_000)),
    own(''),
    own('   '),
    own(42),
    line('custom-title', {}),
    '',
  ), 'Kept');
  assert.equal(await title(given('Given'), own('')), 'Given');
});

test('a result of a tool that quotes a title is not one', async () => {
  assert.equal(await title(line('user', { toolUseResult: own('quoted') })), '');
});

test('a transcript that is not there gives none', async () => {
  assert.equal((await titlesOf(join(throwawayFolder(), 'missing.jsonl'))).length, 0);
});

test('a transcript that went on is read again', async () => {
  const file = join(throwawayFolder(), 'chat.jsonl');
  await writeFile(file, `${given('Earlier')}\n`);
  assert.deepEqual(await titlesOf(file), ['Earlier']);
  await writeFile(file, `${given('Earlier')}\n${given('Later')}\n`);
  assert.deepEqual(await titlesOf(file), ['Later']);
});
