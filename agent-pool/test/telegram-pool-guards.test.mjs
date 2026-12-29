// The pool panel by itself, against a made-up pool and a Bot API that fails when told to: what a tap says must be
// what was done, also when Telegram or the running proxy fails, and nothing may be done to another account.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createPoolPanel } from '../src/server/telegram-pool.mjs';
import { createPoolActions } from '../src/server/pool-actions.mjs';
import { cleanError, keyOf } from '../src/server/telegram-pool-words.mjs';

const ME = 42, MSG = 7;
const sleep = ms => new Promise(r => { setTimeout(r, ms); });
const refusal = (code, message, retryAfter) => Object.assign(new Error(message), { code, retryAfter });
async function until(what, fn, ms = 8000) {
  for (const end = Date.now() + ms; Date.now() < end; await sleep(10)) if (fn()) return;
  throw new Error(`timed out: ${what}`);
}

/** A pool as overview() shows it, whose commands change it. `out` is what the next command answers. */
function madeUpPool() {
  const account = (n, name) => ({ id: `id-${n}`, index: n, name, provider: 'anthropic', live: { status: 'active' } });
  const s = { up: true, managed: true, startedAt: 1, stopped: [], currents: [], autoOrder: false, sessions: { active: 1 },
    awake: { supported: true, wanted: false }, accounts: [account(0, 'one'), account(1, 'two'), account(2, 'three')],
    settings: { threshold: 98, distribute: 'off', probe: 0, expiry: false, stop: { mode: 'off', accounts: [] } } };
  const pool = { s, ran: [], out: {}, reloaded: true, deaf: false };
  const effects = {
    disable: name => { s.accounts.find(a => a.name === name).disabled = true; },
    enable: name => { s.accounts.find(a => a.name === name).disabled = false; },
    switch: name => { for (const a of s.accounts) if (a.live) a.live.active = a.name === name; },
    threshold: v => { s.settings.threshold = Number(v); },
  };
  s.accounts.forEach(a => { a.disabled = false; });
  pool.actions = {
    overview: async () => structuredClone(s),
    async command([verb, value]) {
      pool.ran.push(`${verb} ${value}`);
      if (!pool.deaf) effects[verb](value);
      return { code: 0, out: '', err: '', ...pool.out };
    },
    stopProxy() {
      Object.assign(s, { up: false, managed: false });
      return null;
    },
    async setOrder(list) {
      const names = (await list()).map(x => x.name);
      s.accounts = names.map(n => s.accounts.find(a => a.name === n));
      return pool.reloaded;
    },
    async setAutoOrder(on) {
      s.autoOrder = on;
      return pool.reloaded;
    },
    async setStopRule(rule) {
      if (pool.fail) throw new Error(pool.fail);
      s.settings.stop = rule;
      return pool.reloaded;
    },
  };
  return pool;
}
/** `fault(method, body, count)` gives an error to fail a call with; count is how often that method was called. */
function world({ fault = () => null } = {}) {
  const w = { pool: madeUpPool(), shown: new Map([[MSG, null]]), calls: [], fault, next: 100 };
  const call = async (method, body) => {
    w.calls.push(method);
    const e = await w.fault(method, body, w.calls.filter(m => m === method).length);
    if (e) throw e;
    if (method === 'answerCallbackQuery') return true;
    const id = method === 'sendMessage' ? w.next++ : body.message_id;
    w.shown.set(id, body);
    return { message_id: id };
  };
  const panel = createPoolPanel({ call, chat: () => ME, control: () => true, actions: () => w.pool.actions, staleSeconds: 300 });
  w.press = (data, id = MSG) => panel.press({ id: 'q', data: `pool:${data}`, message: { message_id: id, chat: { id: ME } } });
  w.command = text => panel.command(text, Date.now() / 1000);
  w.text = (id = MSG) => w.shown.get(id)?.text || '';
  w.key = n => keyOf(w.pool.s.accounts.find(a => a.id === `id-${n}`));
  w.says = (pattern, id) => until(`${pattern}, not ${w.text(id)}`, () => pattern.test(w.text(id)));
  w.buttons = (id = MSG) => w.shown.get(id).reply_markup.inline_keyboard.flat().map(b => b.text);
  return w;
}
const badGateway = refusal(502, 'Bad Gateway');

test('a failed progress line does not make a stopped proxy look running', async () => {
  const w = world({ fault: (m, b) => /^Stopping/.test(b.text) ? badGateway : null });
  w.press('stop:1');
  await w.says(/^The proxy is off now/);
  assert.equal(w.pool.s.up, false);
});

test('a result is shown after faults of Telegram, also 429', async () => {
  for (const e of [badGateway, refusal(0, 'Could not reach Telegram.'), refusal(429, 'Too Many Requests', 1)]) {
    const w = world({ fault: (m, b, n) => m === 'editMessageText' && n < 3 ? e : null });
    w.press(`off:${w.key(0)}`);
    await w.says(/^one is turned off now/);
    assert.equal(w.calls.filter(m => m === 'editMessageText').length, 3);
  }
});

test('a result that cannot be put into its message comes as a new one, once', async () => {
  const w = world({ fault: m => m === 'editMessageText' ? badGateway : null });
  w.press(`off:${w.key(0)}`);
  await until('a new message', () => w.shown.has(100));
  assert.match(w.text(100), /^one is turned off now/);
  assert.equal(w.calls.filter(m => m === 'editMessageText').length, 3, 'tries have a limit');
  const gone = world({ fault: m => m === 'editMessageText' ? refusal(400, 'message to edit not found') : null });
  gone.press('stop:1');
  await until('a new message', () => gone.shown.has(100));
  await sleep(50);
  assert.match(gone.text(100), /^The proxy is off now/);
  assert.equal(gone.shown.size, 2, 'and none for the progress');
});

test('a long wait asked for by Telegram does not hold up the line', async () => {
  const w = world({ fault: (m, b, n) => m === 'editMessageText' && n === 1 ? refusal(429, 'Too Many Requests', 3600) : null });
  w.press('v:home');
  w.press('v:proxy');
  await w.says(/^Proxy/);
});

test('an account the running proxy has not loaded is not put to use', async () => {
  const w = world(), a = w.pool.s.accounts[0];
  a.live = null;
  w.press(`v:account:${w.key(0)}`);
  await w.says(/It cannot be put to use now: the running proxy has not loaded this account\. Sign in to it again in the app/);
  assert(!w.buttons().includes('Use it now'));
  w.press(`use:${w.key(0)}`);
  await w.says(/^Not done: the running proxy has not loaded this account/);
  assert.deepEqual(w.pool.ran, []);
  w.press(`use:${w.key(1)}`);
  await w.says(/^two is in use now/);
});

test('only a refusal by Telegram means that a tap came too late', async () => {
  const late = world({ fault: m => m === 'answerCallbackQuery' ? refusal(400, 'query is too old') : null });
  late.press(`off:${late.key(0)}`);
  await late.says(/^That tap came in too late/);
  assert.equal(late.calls.filter(m => m === 'answerCallbackQuery').length, 1);
  for (const e of [badGateway, refusal(0, 'Could not reach Telegram.'), refusal(429, 'Too Many Requests', 1)]) {
    const never = world({ fault: m => m === 'answerCallbackQuery' ? e : null });
    never.press(`off:${never.key(0)}`);
    await never.says(/^Telegram did not answer in time, so nothing was done\. Tap again/);
    assert.equal(never.calls.filter(m => m === 'answerCallbackQuery').length, 2);
    assert.deepEqual([late.pool.ran, never.pool.ran], [[], []]);
    const once = world({ fault: (m, b, n) => m === 'answerCallbackQuery' && n === 1 ? e : null });
    once.press(`off:${once.key(0)}`);
    await once.says(/^one is turned off now/);
  }
});

test('a tap that waited a minute behind others does nothing', async t => {
  let release;
  const held = new Promise(r => { release = r; });
  const w = world({ fault: (m, b, n) => m === 'editMessageText' && n === 1 ? held : null });
  t.mock.timers.enable({ apis: ['Date'], now: Date.now() });
  w.press('v:home');
  w.press(`off:${w.key(0)}`);
  t.mock.timers.tick(61_000);
  release(null);
  for (let i = 0; i < 100 && !/waited|wait too long/.test(w.text()); i++) await sleep(10);
  assert.match(w.text(), /^That tap had to wait too long for others before it, so nothing was done/);
  assert.deepEqual(w.pool.ran, []);
});

test('a change the running proxy did not take over is not called done', async () => {
  const w = world(), told = /^It is saved, but the running proxy did not confirm that it took it over\. Stop the proxy and start it again/;
  w.pool.out = { err: '[TeamClaude] The running server did not reload: HTTP 500' };
  w.pool.reloaded = false;
  const changes = [`off:${w.key(0)}`, `off:${w.key(0)}`, 'threshold:90', `place:${w.key(0)}:2`, 'auto:on'];
  for (const data of changes) {
    w.press(data);
    await w.says(told);
    w.press('v:home');
    await w.says(/^Agent Pool/);
  }
  w.press('v:rule');
  await w.says(/^Stop when/);
  w.press(`tick:${w.key(0)}:0`);
  w.press('rule:all');
  await w.says(told);
  w.pool.out = {};
  w.press(`off:${w.key(0)}`);
  await w.says(/^one is turned off already/);
  assert.equal(w.pool.ran.length, 4, 'tapped again, the proxy is asked again');
});

test('a command that was ended because the proxy hangs: what is stored decides', async () => {
  const w = world();
  w.pool.out = { code: null, out: 'Disabled account "one"' };
  for (const data of [`off:${w.key(0)}`, 'threshold:90']) {
    w.press(data);
    await w.says(/^It is saved, but the running proxy did not confirm/);
    w.press('v:home');
    await w.says(/^Agent Pool/);
  }
  w.pool.deaf = true;
  w.press(`off:${w.key(1)}`);
  await w.says(/^Not done: it is as it was/);
  w.press(`use:${w.key(1)}`);
  await w.says(/^Not done: the proxy does not answer right now\./);
});

test('a change that did not happen is not called done', async () => {
  const w = world();
  w.pool.deaf = true;
  w.press(`off:${w.key(0)}`);
  await w.says(/^Not done: it is as it was/);
  w.press('v:settings');
  await w.says(/^Settings/);
  w.press('threshold:90');
  await w.says(/^Not done: it is as it was/);
});

test('a name that begins with a dash never reaches the engine', async () => {
  const w = world(), [account] = w.pool.s.accounts, verbs = ['use', 'off', 'on', 'close', 'open'];
  account.name = '--org';
  for (const verb of verbs) w.press(`${verb}:${keyOf(account)}`);
  await until('all were run', () => w.pool.ran.length === verbs.length);
  assert.deepEqual(w.pool.ran, ['switch', 'disable', 'enable', 'cordon', 'uncordon'].map(verb => `${verb} id-0`));
  account.id = null;
  for (const verb of verbs) {
    w.press('v:home');
    await w.says(/^Agent Pool/);
    w.press(`${verb}:${keyOf(account)}`);
    await w.says(/^Not done: its name cannot be told from another\. Rename it in the app/);
  }
  assert.equal(w.pool.ran.length, verbs.length);
});

test('errors show no file, no system code and no address', () => {
  const lines = ["ENOENT: no such file or directory, open '/Users/me/Library/Application Support/Agent Pool/x.json'",
    'cannot read C:\\Program Files\\Agent Pool\\x.json', 'write failed: ENOSPC', 'file:///Users/me/a b/c.js:12', 'see ~/a b/c',
    'open https://user:secret@example.com/x'];
  for (const line of lines) assert.equal(cleanError(`\n${line}\n  at x`), cleanError('EACCES'), line);
  assert.match(cleanError('EACCES'), /Try it in the app/);
  assert.equal(cleanError('Cannot connect to proxy at localhost:3466'), 'Cannot connect to proxy at (address)');
  assert.equal(cleanError('no route to 10.0.0.1:80'), 'no route to (address)');
  assert.equal(cleanError('Choose at least one account.\nmore'), 'Choose at least one account.');
  assert.match(cleanError(''), /did not say why/);
});

test('an error of a change is cleaned before it is sent', async () => {
  const w = world();
  w.pool.out = { code: 1, err: "EACCES: permission denied, open '/Users/me/Application Support/x'" };
  w.press(`off:${w.key(0)}`);
  await w.says(/^Not done: the computer could not do it\./);
  assert.doesNotMatch(w.text(), /EACCES|Users|Support/);
});

test('the order is changed in the one queue, and read in it', async () => {
  const seen = [];
  let line = Promise.resolve();
  const orderly = fn => (line = line.then(fn));
  const remote = { editConfig: async op => { seen.push(op.accounts); }, reloadProxy: async () => false };
  const actions = createPoolActions({ remote, orderly, isAutoOrder: () => false });
  const before = orderly(async () => {
    await sleep(50);
    seen.push('before');
  });
  const read = async () => {
    seen.push('read');
    return ['list'];
  };
  assert.equal(await actions.setOrder(read), false, 'and what the proxy said is handed on');
  await before;
  assert.deepEqual(seen, ['before', 'read', ['list']]);
});

test('ticks are kept when saving them fails', async () => {
  const w = world();
  w.press('v:rule');
  w.press(`tick:${w.key(0)}:0`);
  await w.says(/1 chosen here/);
  w.pool.fail = 'The disk is full.';
  w.press('rule:any');
  await w.says(/^Not done: The disk is full\.[\s\S]*1 chosen here/);
  w.pool.fail = null;
  w.press('rule:any');
  await w.says(/^Saved for 1 account/);
  assert.deepEqual(w.pool.s.settings.stop, { mode: 'any', accounts: ['id-0'] });
});

test('a result in a new message has ticks of its own', async () => {
  const w = world();
  w.press('v:rule');
  w.press(`tick:${w.key(0)}:0`);
  await w.says(/1 chosen here/);
  w.fault = m => m === 'editMessageText' ? refusal(400, 'message to edit not found') : null;
  w.press(`tick:${w.key(1)}:0`);
  await until('a new message', () => w.shown.has(100));
  w.fault = () => null;
  w.press(`tick:${w.key(2)}:0`);
  await w.says(/3 chosen here/);
  w.press('v:home', 100);
  await w.says(/^Agent Pool/, 100);
  w.press('v:ticks:0', 100);
  await w.says(/2 chosen here/, 100);
});

test('a command that is dropped while twenty wait is told', async () => {
  let release;
  const held = new Promise(r => { release = r; });
  const w = world({ fault: (m, b, n) => m === 'editMessageText' && n === 1 ? held : null });
  for (let i = 0; i < 20; i++) w.press('v:home');
  w.command('/pool');
  await until('an answer', () => w.shown.has(100));
  assert.equal(w.text(100), 'Still busy with what you tapped before. Send it again in a moment.');
  release(null);
});
