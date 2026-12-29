// The pool from Telegram: accounts turned off and on, moved, and never mixed up.

import { after, before, test } from 'node:test';
import assert from 'node:assert/strict';
import { LONG, keyOf, poolWorld } from './support/pool-world.mjs';

let w;
before(async () => { w = await poolWorld({ special: { 3: { name: LONG }, 5: { name: 'Twin' }, 6: { name: 'twin' } } }); });
after(() => w?.close());

test('an account is turned off and on, and closed to new conversations', async () => {
  const m = await w.ask('/accounts', /^Accounts/);
  await w.tap(m, /^2\. user-2@/);
  const off = w.button(m, /^Turn off/).callback_data;
  await w.tap(m, /^Turn off/);
  assert.match(m.text, /^user-2@example\.com is turned off now\.[\s\S]*Now: off/);
  assert.equal(w.stored(2).disabled, true);
  await w.pressed(m, off);
  assert.match(m.text, /is turned off already/);
  assert.equal(w.stored(2).disabled, true, 'the same tap twice does not turn it on');
  await w.tap(m, /^Turn on/);
  assert(!w.stored(2).disabled);
  await w.tap(m, /^Take no new/);
  assert.equal(w.stored(2).cordoned, true);
  assert.match(m.text, /takes no new conversations now/);
  await w.tap(m, /^Take new/);
  assert(!w.stored(2).cordoned);
  assert(!w.button(m, /^Use it/), 'not while the proxy is off');
  await w.pressed(m, `pool:use:${keyOf(2)}`);
  assert.match(m.text, /^Not done: the proxy is off/);
});

test('an account is moved to a place, also after others were moved', async () => {
  const m = await w.ask('/accounts', /^Accounts/);
  await w.tap(m, /^3\. very-long/);
  const up = w.button(m, /^Move to place 2$/).callback_data;
  w.press(up, m.id);
  await w.tap(m, /^Move to place 2$/);
  await w.until('both taps', () => /in place 2 already/.test(m.text));
  assert.deepEqual(w.order().slice(0, 4), [1, 3, 2, 4]);
  const list = (await w.api('/api/overview')).accounts.map(a => ({ index: a.index, name: a.name }));
  assert.equal((await w.api('/api/accounts/order', { accounts: list.reverse() })).ok, true);
  await w.pressed(m, up);
  assert.match(m.text, /is in place 2 now/);
  assert.deepEqual(w.order().slice(0, 3), [30, 3, 29]);
  await w.pressed(m, `pool:place:${keyOf(3)}:31`);
  assert.match(m.text, /^Not done: the list is shorter now/);
  await w.pressed(m, `pool:place:${keyOf(1)}:1`);
  assert.equal(w.order()[0], 1);
  await w.pressed(m, 'pool:auto:on');
  assert.match(m.text, /^Auto order is on now/);
  const now = w.order();
  await w.pressed(m, `pool:place:${keyOf(1)}:9`);
  assert.match(m.text, /^Not done: Auto order is on/);
  assert.deepEqual(w.order(), now);
  assert(!w.button(m, /^Move/));
  await w.pressed(m, 'pool:auto:off');
  assert.equal(w.order()[0], 1, 'the own order is back');
});

test('accounts with one name are not mixed up, and a removed one is gone', async () => {
  const m = await w.ask('/accounts', /^Accounts/);
  await w.pressed(m, `pool:off:${keyOf(5)}`);
  assert.match(m.text, /^Twin is turned off now/);
  assert.deepEqual([w.stored(5).disabled, !!w.stored(6).disabled], [true, false]);
  await w.pressed(m, `pool:on:${keyOf(5)}`);
  const cfg = w.config();
  w.write({ ...cfg, accounts: cfg.accounts.filter(a => a.id !== 'ID-SECRET-7') });
  for (const d of [`off:${keyOf(7)}`, `place:${keyOf(7)}:1`, `v:account:${keyOf(7)}`]) {
    await w.pressed(m, `pool:${d}`);
    assert.match(m.text, /hat account is no longer in the pool\.\n\nAccounts/, d);
  }
  assert.equal(w.config().accounts.filter(a => a.disabled).length, 0);
  w.write({ ...w.config(), accounts: cfg.accounts });
});

test('nothing secret was sent', () => w.nothingSecret());
