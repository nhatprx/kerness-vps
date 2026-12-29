// The pool from Telegram: what is shown to whom, against the app with made-up accounts.

import { after, before, test } from 'node:test';
import assert from 'node:assert/strict';
import { ODD, keyOf, poolWorld } from './support/pool-world.mjs';

let w;
before(async () => { w = await poolWorld({ special: { 4: { name: ODD } }, control: false }); });
after(() => w?.close());

test('with control off the state can be read, and nothing changed', async () => {
  const menu = await w.until('the menu', () => w.sent.findLast(x => x.method === 'setMyCommands'));
  const names = menu.b.commands.map(c => c.command);
  for (const c of ['pool', 'accounts', 'proxy', 'settings']) assert(names.includes(c), c);
  const pool = await w.ask('/pool', /^Agent Pool/);
  assert.match(pool.text, /The proxy is off\.[\s\S]*Switch threshold: 98%[\s\S]*Only in the app:/);
  assert.match(pool.text, /Open Agent Pool again to turn it on/);
  await w.tap(pool, /^Settings/);
  assert.match(pool.text, /^Settings\nAuto order: off/);
  assert.deepEqual(pool.reply_markup.inline_keyboard.flat().map(b => b.text), ['Pool', 'Refresh']);
  await w.tap(pool, /^Pool/);
  await w.tap(pool, /^Accounts/);
  await w.tap(pool, /^1\. user-1@/);
  assert.match(pool.text, /^user-1@example\.com\nClaude, place 1 of 30/);
  assert(!w.button(pool, /Turn|Move|Take|Use/));
  const was = JSON.stringify(w.config());
  const changes = [`off:${keyOf(1)}`, `place:${keyOf(1)}:3`, 'threshold:90', 'auto:on', 'awake:on', 'start', 'rule:all', 'rule:off'];
  for (const d of changes) {
    await w.pressed(pool, `pool:${d}`);
    assert.match(pool.text, /^Nothing was changed\.[\s\S]*Open Agent Pool again to turn it on/, d);
  }
  assert.equal(JSON.stringify(w.config()), was);
  assert.equal((await w.api('/api/overview')).managed, false);
});

test('strangers, old commands and late taps do nothing; a path is not a command', async () => {
  assert.equal((await w.api('/api/telegram/options', { control: true })).control, true);
  const m = await w.ask('/accounts@pool_bot', /^Accounts/), from = w.nextMessage;
  w.say('/pool', { chat: { id: 666, type: 'private' } });
  w.press(`pool:off:${keyOf(1)}`, m.id, { message: { message_id: m.id, chat: { id: 666 } } });
  await w.pressed(m, `pool:off:${keyOf(1)}`, { id: 'old' });
  assert.match(m.text, /^That tap came in too late, so nothing was done/);
  assert.equal(w.nextMessage, from, 'no answer to a stranger');
  assert(!w.stored(1).disabled);
  await w.ask('/proxy', /^Proxy/);
  w.say('/settings', { date: Math.floor(Date.now() / 1000) - 900 });
  const late = await w.until('an old command', () => [...w.messages.values()].find(x => /^That was sent a while ago/.test(x.text)));
  assert(!late.reply_markup);
  await w.ask('/settings/app.js is broken', /^No Claude Code chat/);
  const forAgents = [...w.messages.values()].filter(x => /^(No Claude|Which chat)/.test(x.text));
  assert.equal(forAgents.length, 1, 'only the path was meant for an agent');
});

test('long and odd names, one message for all, and a new one when it was deleted', async () => {
  const from = w.nextMessage, m = await w.ask('/accounts', /^Accounts/);
  for (let i = 0; i < 2; i++) await w.tap(m, /^Next/);
  assert.match(m.text, /Page 3 of 3, 30 accounts/);
  await w.pressed(m, `pool:v:account:${keyOf(4)}`);
  assert(m.text.startsWith('*bold* <b>[x](y)</b> `code` line 2\n') && !m.parse_mode, 'names are shown as they are');
  assert.equal(w.nextMessage, from + 1, 'one message for all of it');
  w.messages.delete(m.id);
  w.press('pool:v:home', m.id);
  await w.until('a new one instead', () => w.nextMessage === from + 2);
});

test('nothing secret was sent', () => w.nothingSecret());
