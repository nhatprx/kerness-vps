// Account order, auto order, stop rule, keep awake and the shared rules, checked in what is stored.
import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import { existsSync, readFileSync, writeFileSync, mkdirSync } from 'node:fs';
import { join } from 'node:path';
import { ACCOUNTS, apiWorld } from './support/api-world.mjs';

const OK = { status: 200, body: { ok: true } };
const AUTO_ON = 'Auto order is on. Turn it off to set the order by hand.';
let w;

// Saved quota: b's week ends soon with much unused, so auto order puts it first.
function savedQuota({ data, env }) {
  const soon = Date.now() + 6 * 3600_000, later = Date.now() + 160 * 3600_000;
  writeFileSync(join(data, 'agent-pool.state.json'), JSON.stringify({ quota: [
    { id: 'id-a', name: 'a@example.com', quota: { unified7d: 0.9, unified7dReset: later } },
    { id: 'id-b', name: 'b@example.com', quota: { unified7d: 0.1, unified7dReset: soon } },
  ] }));
  mkdirSync(env.CLAUDE_CONFIG_DIR, { recursive: true });
  writeFileSync(join(env.CLAUDE_CONFIG_DIR, 'CLAUDE.md'),
    'mine\n\n<!-- agent-pool:rules:start -->\nold\n<!-- agent-pool:rules:end -->\n');
}

before(async () => { w = await apiWorld({ prepare: savedQuota }); });
after(() => w?.close());

const overview = async () => (await w.get('/api/overview')).body;
const names = async () => (await overview()).accounts.map(a => a.id);
const priorities = () => Object.fromEntries(w.stored('agent-pool.json').accounts.map(a => [a.id, a.priority]));
const given = Object.fromEntries(ACCOUNTS.map(a => [a.id, a.priority]));
const rows = ids => ids.map(id => {
  const index = ACCOUNTS.findIndex(a => a.id === id);
  return { index, name: ACCOUNTS[index].name };
});

test('saved quota is shown while the proxy is off', async () => {
  const o = await overview();
  assert.deepEqual([o.demo, o.up, o.sessions, o.current], [false, false, null, null]);
  assert.deepEqual(o.accounts.slice(0, 3).map(a => [a.live, a.quotaSource]), [[null, 'saved'], [null, 'saved'], [null, null]]);
});

test('order by hand', async () => {
  assert.deepEqual(await w.post('/api/accounts/order', { accounts: rows(['id-c', 'id-a', 'id-b', 'id-d', 'id-e']) }), OK);
  assert.deepEqual(await names(), ['id-c', 'id-a', 'id-b', 'id-d', 'id-e']);
  assert.deepEqual(priorities(), { 'id-c': 0, 'id-a': 1, 'id-b': 2, 'id-d': 3, 'id-e': 4 });
  const short = await w.post('/api/accounts/order', { accounts: rows(['id-a']) });
  assert.equal(short.status, 409);
  assert.deepEqual(await w.post('/api/accounts/order', { accounts: rows(['id-a', 'id-b', 'id-c', 'id-d', 'id-e']) }), OK);
  assert.deepEqual(priorities(), given);
});

test('auto order reorders, blocks the order by hand, and puts priorities back', async () => {
  assert.deepEqual(await w.post('/api/accounts/auto-order', { on: true }), OK);
  assert.equal((await overview()).autoOrder, true);
  assert.deepEqual(await names(), ['id-b', 'id-c', 'id-a', 'id-d', 'id-e']);
  const app = w.stored('app-settings.json');
  assert.deepEqual(app, { autoOrder: true, manual: given, keepAwake: false });
  const byHand = await w.post('/api/accounts/order', { accounts: rows(['id-a', 'id-b', 'id-c', 'id-d', 'id-e']) });
  assert.deepEqual(byHand, { status: 409, body: { error: AUTO_ON } });
  assert.deepEqual(await w.post('/api/accounts/auto-order', { on: true }), OK);
  assert.deepEqual(w.stored('app-settings.json'), app, 'on again changes nothing');
  assert.deepEqual(await w.post('/api/accounts/auto-order', { on: false }), OK);
  assert.deepEqual(priorities(), given);
  assert.deepEqual(w.stored('app-settings.json'), { autoOrder: false, manual: {}, keepAwake: false });
});

test('stop rule', async () => {
  const stop = async () => (await overview()).settings.stop;
  assert.deepEqual(await stop(), { mode: 'off', accounts: [] });
  const set = { mode: 'any', accounts: ['id-b', 'unknown', 'id-b', 'id-a'] };
  assert.deepEqual(await w.post('/api/stop-rule', set), OK);
  assert.deepEqual(await stop(), { mode: 'any', accounts: ['id-b', 'id-a'] });
  assert.deepEqual(w.stored('agent-pool.json').stopWhenOut, { mode: 'any', accounts: ['id-b', 'id-a'] });
  const none = await w.post('/api/stop-rule', { mode: 'all', accounts: ['unknown'] });
  assert.deepEqual(none, { status: 409, body: { error: 'Choose at least one account to stop on.' } });
  assert.deepEqual(await stop(), { mode: 'any', accounts: ['id-b', 'id-a'] }, 'unchanged');
  assert.deepEqual(await w.post('/api/stop-rule', { mode: 'off' }), OK);
  assert.equal(w.stored('agent-pool.json').stopWhenOut, undefined);
});

test('keep awake is stored, and not active while the proxy is off', async () => {
  for (const on of [true, false]) {
    const supported = (await overview()).awake.supported;
    if (on && !supported) continue;
    assert.deepEqual(await w.post('/api/awake', { on }), OK);
    assert.deepEqual((await overview()).awake, { wanted: on, active: false, supported });
    assert.equal(w.stored('app-settings.json').keepAwake, on);
  }
});

async function checkSaved(files, text) {
  const { status, body } = await w.post('/api/rules', { files });
  assert.equal(status, 200);
  assert.deepEqual(Object.keys(body).sort(), ['files', 'maxBytes', 'readOnly', 'updatedAt']);
  assert.equal(body.readOnly, false);
  assert.deepEqual((await w.get('/api/rules')).body, body);
  assert.equal(w.stored('rules.json').text, text);
  return body.files;
}

test('shared rules are saved, read, joined and emptied', async () => {
  const one = [{ name: 'dir/one.md', text: '\uFEFF# One\r\nbe kind\r\n' }];
  assert.deepEqual(await checkSaved(one, '# One\nbe kind'), [{ name: 'one.md', text: '# One\nbe kind' }]);
  const old = join(w.env.CLAUDE_CONFIG_DIR, 'CLAUDE.md');
  assert.equal(readFileSync(old, 'utf8'), 'mine\n', 'the block of an old version is removed');
  assert(existsSync(join(w.data, 'rules-backups')));
  const joined = '<file name="a.md">\nA\n</file>\n\n<file name="b.md">\nB\n</file>';
  await checkSaved([{ name: 'a.md', text: 'A' }, { name: 'b.md', text: 'B' }], joined);
  assert.deepEqual(await checkSaved([], ''), []);
});

test('rules over the limits are refused and the saved ones stay', async () => {
  await w.post('/api/rules', { files: [{ name: 'a.md', text: 'keep' }] });
  const big = await w.post('/api/rules', { files: [{ name: 'b.md', text: 'x'.repeat(65 * 1024) }] });
  const error = 'The rule files are 65 KB together; 64 KB at most, since they go with every request.';
  assert.deepEqual(big, { status: 400, body: { error } });
  const many = Array.from({ length: 51 }, (_, i) => ({ name: `${i}.md`, text: 'x' }));
  assert.deepEqual(await w.post('/api/rules', { files: many }), { status: 400, body: { error: 'Too many rule files (50 at most).' } });
  assert.equal(w.stored('rules.json').text, 'keep');
});

test('demo mode refuses to save rules', async () => {
  const demo = await apiWorld({ demo: true });
  try {
    const r = await demo.post('/api/rules', { files: [] });
    assert.deepEqual(r, { status: 400, body: { error: 'Rules are disabled in demo mode.' } });
    const start = await demo.post('/api/proxy/start', {});
    assert.deepEqual(start, { status: 409, body: { error: 'Demo mode: the fake accounts have no tokens, so the proxy cannot start.' } });
  } finally {
    await demo.close();
  }
});
