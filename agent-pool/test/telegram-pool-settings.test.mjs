// The pool from Telegram: settings and the stop rule, and the endpoints of the window that share their code.

import { after, before, test } from 'node:test';
import assert from 'node:assert/strict';
import { mkdirSync, rmdirSync } from 'node:fs';
import { join } from 'node:path';
import { keyOf, poolWorld } from './support/pool-world.mjs';

let w;
before(async () => { w = await poolWorld({ special: { 9: { provider: 'codex', accountId: 'x' } } }); });
after(() => w?.close());

test('settings are stored, and only what is offered is taken', async () => {
  const m = await w.ask('/settings', /^Settings/);
  await w.tap(m, /^Switch threshold/);
  await w.tap(m, /^90%/);
  assert.match(m.text, /^The switch threshold is 90% now\.\n\nSettings/);
  assert.equal(w.config().switchThreshold, 0.9);
  await w.tap(m, /^Spread/);
  await w.tap(m, /by time to reset/);
  assert.match(m.text, /^Sessions are spread like this now: adaptive, by time to reset/);
  assert.equal(w.config().adaptiveDistribution.scoring, 'pressure');
  for (const v of ['on', 'load', 'adaptive:burndown', 'off']) {
    await w.pressed(m, `pool:spread:${v}`);
    assert.match(m.text, /^Sessions are spread like this now/, v);
  }
  await w.tap(m, /^Check quota/);
  await w.tap(m, /^Every 5 min/);
  assert.equal(w.config().quotaProbeSeconds, 300);
  await w.pressed(m, 'pool:check:0');
  assert.equal(w.config().quotaProbeSeconds, 0);
  await w.tap(m, /^Turn prefer expiring quota on/);
  assert.match(m.text, /Prefer expiring quota: on/);
  await w.tap(m, /^Turn prefer expiring quota off/);
  if ((await w.api('/api/overview')).awake.supported) {
    await w.tap(m, /^Turn keep awake on/);
    assert.match(m.text, /Keep awake: on, once the proxy runs/);
    await w.tap(m, /^Turn keep awake off/);
  }
  const was = JSON.stringify(w.config());
  for (const d of ['threshold:1', 'threshold:--help', 'spread:x', 'check:1', 'auto:yes', 'rule:x']) {
    await w.pressed(m, `pool:${d}`);
    assert.match(m.text, /^Not done: that choice is no longer offered/, d);
  }
  await w.pressed(m, 'pool:constructor:x');
  assert.match(m.text, /^That button is from another version/);
  assert.equal(JSON.stringify(w.config()), was);
});

test('the stop rule changes with Save, not with a tick', async () => {
  const m = await w.ask('/settings', /^Settings/);
  await w.tap(m, /^Stop when out/);
  assert(!w.button(m, /^Save/), 'nothing chosen, nothing to save');
  w.press(`pool:tick:${keyOf(1)}:0`, m.id);
  await w.pressed(m, `pool:tick:${keyOf(9)}:0`);
  await w.until('both are chosen', () => /2 chosen here/.test(m.text));
  await w.tap(m, /^Next/);
  assert.match(m.text, /2 chosen here[\s\S]*Page 2 of 3/);
  assert.equal(w.config().stopWhenOut, undefined);
  await w.tap(m, /^Save: stop when any/);
  assert.match(m.text, /^Saved for 2 accounts\.[\s\S]*when any of 2 chosen accounts is out/);
  assert.deepEqual(w.config().stopWhenOut, { mode: 'any', accounts: ['ID-SECRET-1', 'ID-SECRET-9'] });
  const other = await w.ask('/settings', /^Settings/);
  await w.pressed(other, `pool:untick:${keyOf(1)}:0`);
  assert.match(other.text, /^Not done: what was chosen in this message is no longer known/);
  await w.pressed(await w.ask('/pool', /^Agent Pool/), 'pool:rule:all');
  assert.equal(w.config().stopWhenOut.mode, 'any');
  await w.tap(m, /^Turn it off/);
  assert.equal(w.config().stopWhenOut, undefined);
});

test('the endpoints of the window answer as before', async () => {
  const ask = async (path, body) => {
    const r = await w.app.request(path, body);
    return [r.status, (await r.json()).error];
  };
  const auto = on => ask('/api/accounts/auto-order', { on });
  assert.equal((await auto(true))[0], 200);
  assert.deepEqual(await ask('/api/accounts/order', { accounts: [] }), [409, 'Auto order is on. Turn it off to set the order by hand.']);
  assert.equal((await auto(false))[0], 200);
  assert.match((await ask('/api/accounts/order', { accounts: [] }))[1], /changed in the meantime/);
  assert.match((await ask('/api/stop-rule', { mode: 'all', accounts: ['nobody'] }))[1], /Choose at least one/);
  assert.equal((await ask('/api/awake', { on: false }))[0], 200);
  // A folder in the way: the setting cannot be written.
  mkdirSync(join(w.data, 'app-settings.json.tmp'));
  assert.equal((await ask('/api/awake', { on: false }))[0], 500, 'not saved is a fault, not a refusal');
  const m = await w.ask('/settings', /^Settings/);
  await w.pressed(m, 'pool:awake:off');
  assert.match(m.text, /^Not done: the computer could not do it\./);
  rmdirSync(join(w.data, 'app-settings.json.tmp'));
});

test('nothing secret was sent', () => w.nothingSecret());
