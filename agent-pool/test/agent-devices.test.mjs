// Chats of another device, which arrive through the remote gateway; quota alerts; and unlinking the bot.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { existsSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import { needsClaude } from './support/claude-program.mjs';
import { agentWorld, checkEveryMessage, DEVICE_KEY, USER_SETTINGS } from './support/world.mjs';
import { sleep } from './support/wait.mjs';

const SESSION = '99999999-1111-4111-8111-111111111111';

function device(gateway) {
  return (tools, headers = {}) => fetch(`${gateway}/v1/messages`, {
    method: 'POST',
    headers: { 'content-type': 'application/json', 'x-api-key': DEVICE_KEY, 'x-claude-code-session-id': SESSION, ...headers },
    body: JSON.stringify({
      model: 'claude-opus-5-6', stream: true, max_tokens: 9, system: 'Primary working directory: /home/me/blog\n',
      tools: tools ? [{ name: 'Bash', input_schema: { type: 'object' } }] : [], messages: [{ role: 'user', content: 'hi' }],
    }),
  }).then(r => r.text());
}

async function answersOfADevice(w) {
  const file = join(w.data, 'gateway');
  const gateway = await w.until('gateway', () => existsSync(file) && readFileSync(file, 'utf8').trim());
  const ask = device(gateway), n = w.next();
  await ask(false);
  await ask(true, { 'x-claude-code-agent-id': 'z' });
  await sleep(500);
  assert(!w.find(/laptop/, n), 'side requests are not answers');
  assert.match(await ask(true), /ANSWER/);
  const answer = await w.until('device answer', () => w.find(/blog[^]*laptop[^]*ANSWER/, n));
  const next = w.next();
  w.say('hi there', answer.id);
  await w.until('device cannot be written to', () => w.find(/another device/, next));
  return ask;
}

async function quota(w, ask) {
  const n = w.next();
  w.api.used = '0.93';
  await ask(true);
  await w.until('nearly out', () => w.find(/is at 93%/, n));
  w.api.used = '0.99';
  await ask(true);
  await w.until('out', () => w.find(/is used up/, n));
  w.api.used = '0.01';
  assert.equal(w.all().filter(m => m.id >= n && /quota is/.test(m.text)).length, 2);
}

async function unlinked(w) {
  await w.app.api('/api/telegram/disconnect', {});
  assert.deepEqual(w.settings(), JSON.parse(USER_SETTINGS), 'hook removed, the user\'s own kept');
  assert(!existsSync(join(w.data, 'telegram.json')));
}

test('other devices, quota and unlinking', { skip: needsClaude(), timeout: 300_000 }, async t => {
  const w = await agentWorld(t, { tunnel: true });
  await w.app.api('/api/telegram/options', { prompts: true });
  let ask;
  await t.test('an answer of another device is read at the gateway', async () => { ask = await answersOfADevice(w); });
  await t.test('quota running out is told once per step', () => quota(w, ask));
  await t.test('unlinking removes the hooks and the token', () => unlinked(w));
  checkEveryMessage(w);
});
