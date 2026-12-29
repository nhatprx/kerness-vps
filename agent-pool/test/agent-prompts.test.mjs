// Permission prompts and questions of chats on the computer, answered from Telegram or there.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { needsClaude } from './support/claude-program.mjs';
import { agentWorld, checkEveryMessage } from './support/world.mjs';

async function hooksInstalled(w) {
  await w.app.api('/api/telegram/options', { prompts: true });
  assert.equal(w.settings().hooks.PermissionRequest.length, 2);
}

async function question(w) {
  const n = w.next(), terminal = w.terminal('ASKQ now');
  const asked = await w.until('question asked', () => w.find(/Which color/, n), 20_000);
  w.press(w.button(asked, /Blue/), asked.id);
  await w.until('question answered', () => /"Which color\?[^]{0,30}Blue|Blue/.test(w.api.log.join('\n'))
    && /Answered: Blue/.test(w.message(asked.id).text));
  terminal.close();
  return asked;
}

async function answeredOnTheComputer(w, after) {
  const terminal = w.terminal('go USETOOL');
  const asked = await w.until('terminal prompt asked', () => w.find(/Asks to:/, after.id + 1), 20_000);
  await w.until('steps', () => w.find(/Working: [^]*make dir/, after.id + 1), 8000);
  terminal.enter();
  await w.until('answered on the computer', () => /Answered on the computer/.test(w.message(asked.id).text), 15_000);
  assert.equal(w.message(asked.id).reply_markup.inline_keyboard.length, 0);
  terminal.close();
}

async function outsideThePool(w) {
  const n = w.next();
  await w.print('x USETOOL', { extra: { ANTHROPIC_BASE_URL: w.api.url } });
  assert(!w.find(/Asks to:/, n), 'outside the pool');
}

test('prompts of chats on the computer', { skip: needsClaude({ terminal: true }), timeout: 300_000 }, async t => {
  const w = await agentWorld(t);
  let asked;
  await t.test('the hook is added next to the user\'s own', () => hooksInstalled(w));
  await t.test('a question is answered from Telegram', async () => { asked = await question(w); });
  await t.test('a prompt answered on the computer is closed in Telegram', () => answeredOnTheComputer(w, asked));
  await t.test('a chat that does not go through the pool is not asked about', () => outsideThePool(w));
  checkEveryMessage(w);
});
