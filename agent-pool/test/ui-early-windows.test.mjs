// Settings, Rotation, "Start 5-hour windows early", in Node with a stand-in for the page: what it says about each
// account, and which command Save runs.
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';

const elements = new Map(), HOUR = 3_600_000;
function element(selector) {
  if (!elements.has(selector)) {
    elements.set(selector, { hidden: false, checked: false, value: '', innerHTML: '', textContent: '', addEventListener() {},
      classList: { add() {}, remove() {}, toggle() {} } });
  }
  return elements.get(selector);
}
globalThis.document = { querySelector: element, querySelectorAll: () => [], addEventListener() {}, createTextNode: t => t };
globalThis.TOKEN = 'made-up';
let overview;
globalThis.fetch = async () => new Response(JSON.stringify(overview));
const { loadOverview } = await import('../src/ui/js/base/pool-state.mjs');
const { drawEarly, earlyCommands, fillEarly } = await import('../src/ui/js/settings/early-windows.mjs');

const account = (name, more = {}) => ({ name, type: 'oauth', provider: 'anthropic', disabled: false, quota: null, ...more });
beforeEach(() => {
  overview = { up: true, settings: { warmup: 600, warmupSchedule: null }, warm: null, accounts: [] };
});
async function open(settings = overview.settings) {
  overview.settings = settings;
  await loadOverview();
  fillEarly(settings);
}
const list = () => element('#warmList').innerHTML.replace(/<[^>]+>/g, ' ').replace(/\s+/g, ' ').trim();

test('each Claude account says whether its window runs, and why it could not be started', async () => {
  const said = (name, status, error = null) => ({ name, status, error });
  overview.accounts = [
    account('runs', { quota: { h5Reset: Date.now() + 2 * HOUR } }), account('over', { quota: { h5Reset: Date.now() - HOUR } }),
    account('now'), account('missing'), account('refused<b>'), account('off', { disabled: true }),
    account('codex', { provider: 'codex' }), account('key', { type: 'apikey' }), account('unmetered'),
  ];
  overview.warm = { nextRunAt: new Date().toISOString(), accounts: [said('runs', 'ok'), said('over', 'ok'), said('now', 'running'),
    said('missing', 'error', 'spawn claude ENOENT'), said('refused<b>', 'error', 'claude exited 1'), said('off', 'never'),
    said('codex', 'not-applicable'), said('key', 'not-applicable'), said('unmetered', 'not-applicable')] };
  await open();
  assert.match(list(), new RegExp(['^runs Running, resets in 2h 0m', 'over Not started yet', 'now Starting now',
    'missing Claude Code was not found on this computer',
    'refused&lt;b&gt; Not started yet, another try follows: Claude Code ended with error 1',
    'off Account is off', 'Next look at \\d\\d:\\d\\d\\.$'].join(' ')));
});

test('it says why an account waits, and which of two with one name is meant', async () => {
  const reset = Date.now() + 26 * HOUR;
  overview.accounts = [
    account('spent', { quota: { d7Reset: reset } }), account('over'),
    account('signed out', { live: { status: 'error', error: 'Sign in <again>' } }), account('limited', { live: { status: 'throttled' } }),
    account('closed', { cordoned: true }), account('same', { id: 'a' }), account('same', { id: 'b' }), account('silent', { id: 'c' }),
  ];
  const plain = overview.accounts.slice(0, 5).map(a => ({ name: a.name, status: 'ok', weekSpent: a.name === 'spent' }));
  overview.warm = { nextRunAt: null, accounts: [...plain, { id: 'a', name: 'same', status: 'never' },
    { id: 'b', name: 'same', status: 'running' }, { id: 'c', name: 'silent', status: 'ok', restsUntil: new Date(reset).toISOString() }] };
  await open();
  assert.equal(list(), 'spent Weekly quota at the switch threshold, resets in 1d 2h over Not started yet '
    + 'signed out Sign in &lt;again&gt; limited Waits: the account is rate-limited closed Takes no new chats same Not started yet same Starting now silent Started');
});

test('nothing is listed while it is off, and without the proxy it says so', async () => {
  overview.accounts = [account('a')];
  await open({ warmup: 0, warmupSchedule: null });
  assert.equal(element('#warmList').hidden, true);
  overview.up = false;
  await open({ warmup: 600, warmupSchedule: null });
  assert.equal(element('#warmList').hidden, false);
  assert.match(list(), /The proxy is off/);
  overview.accounts = [];
  overview.up = true;
  await open();
  assert.match(list(), /No Claude accounts yet/);
});

test('turning it off, and an untouched page', async () => {
  for (const settings of [{ warmup: 900 }, { warmup: 0, warmupSchedule: { mode: 'rolling', resetTime: '7:30', timezone: 'Asia/Tokyo' } }]) {
    await open(settings);
    assert.deepEqual(await earlyCommands(), [], 'saving without a change keeps what is set');
    element('#warmOn').checked = false;
    assert.deepEqual(await earlyCommands(), [['warmup', 'off']]);
  }
});

test('another time of day: only a real one is taken', async () => {
  await open({ warmup: 600, warmupSchedule: null });
  element('#warmMode').value = 'reset';
  for (const time of ['', '25:00', '9:60', '9', '09:00; x']) {
    element('#warmTime').value = time;
    await assert.rejects(earlyCommands(), /must be HH:MM/, time);
  }
  element('#warmTime').value = '09:05';
  element('#warmTz').value = 'Asia/Tokyo';
  assert.deepEqual(await earlyCommands(), [['warmup', 'reset', '09:05', '--timezone', 'Asia/Tokyo']]);
  drawEarly();
});
