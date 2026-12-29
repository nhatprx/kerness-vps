// The Accounts tab and the page of one account, in Node with a stand-in for the page: which account a click is about,
// and what the engine is told to do.
import { beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { readdirSync, readFileSync } from 'node:fs';

const elements = new Map();
function element(selector) {
  if (!elements.has(selector)) {
    const classes = new Set(), listeners = {};
    elements.set(selector, {
      hidden: false, disabled: false, value: '', textContent: '', innerHTML: '', dataset: {}, style: {}, listeners,
      classList: {
        add: c => classes.add(c), remove: c => classes.delete(c), contains: c => classes.has(c),
        toggle: (c, on) => (on ? classes.add(c) : classes.delete(c)),
      },
      addEventListener: (type, fn) => { listeners[type] = fn; },
      insertAdjacentHTML() {}, append() {}, focus() {}, contains: () => false,
    });
  }
  return elements.get(selector);
}
globalThis.document = { querySelector: element, querySelectorAll: () => [], addEventListener() {}, createTextNode: t => t };
globalThis.TOKEN = 'made-up';
globalThis.localStorage = { getItem: () => null, setItem() {} };
globalThis.EventSource = class { close() {} };

const NAME = 'me@example.com';
const account = (id, more = {}) => ({
  id, index: 0, name: NAME, email: null, type: 'oauth', provider: 'anthropic', priority: 0, quota: null, live: { active: false }, ...more,
});
const overview = {
  up: true, stopped: [], autoOrder: false, settings: { threshold: 98 },
  accounts: [
    account('claude-id', { live: { active: true, lastUsed: Date.now() } }), account('codex-id', { provider: 'codex' }),
    account('key-id', { name: 'api-1', type: 'apikey' }), account('other-id', { name: 'other@example.com', provider: 'codex' }),
  ],
};
let ran = [];
globalThis.fetch = async (path, options) => {
  if (path === '/api/run') ran.push(JSON.parse(options.body).args);
  return new Response(JSON.stringify(path === '/api/overview' ? overview : { error: 'made-up' }), { status: path === '/api/run' ? 500 : 200 });
};
const { loadOverview, onOverview } = await import('../src/ui/js/base/pool-state.mjs');
const { drawAccounts, onAccounts } = await import('../src/ui/js/accounts/chosen-account.mjs');
const { drawAccountList } = await import('../src/ui/js/accounts/account-list.mjs');
const { drawDetails, closeDetails } = await import('../src/ui/js/accounts/account-details.mjs');
await import('../src/ui/js/accounts/account-actions.mjs');
const { drawOverview } = await import('../src/ui/js/overview/overview-page.mjs');
onAccounts(drawAccountList);
onAccounts(drawDetails);
onOverview(drawAccounts);
onOverview(drawOverview);
await loadOverview();

const settled = () => new Promise(resolve => { setTimeout(resolve, 30); });
const target = (selector, dataset) => ({ target: { closest: s => (s === selector ? { dataset } : null) } });
function open(i, tab = 'actions') {
  element('#acctList').listeners.click(target('.acct', { i: String(i) }));
  element('#detailTabs').onclick(target('[data-dtab]', { dtab: tab }));
}
async function act(name) {
  element('#detail').listeners.click(target('button[data-a]', { a: name }));
  await settled();
}
beforeEach(() => {
  ran = [];
  closeDetails();
});

test('the page of an account is about the one that was opened, not another of its name', async () => {
  open(1);
  assert.match(element('#detailSub').innerHTML, /Codex/);
  assert.equal(element('#acctList').innerHTML.match(/class="acct sel"/g).length, 1);
  await act('switch');
  assert.deepEqual(ran, [['switch', 'codex-id']]);
  open(1, 'settings');
  assert.match(element('#detail').innerHTML, /2 of 4/);
  element('#detail').listeners.change({ target: { checked: false, dataset: { d: 'enabled' } } });
  await settled();
  assert.deepEqual(ran.at(-1), ['disable', 'codex-id']);
  assert.match(element('#toast').textContent, /made-up/);
});

test('an account with a name of its own is told by the name', async () => {
  open(3);
  await act('switch');
  assert.deepEqual(ran, [['switch', 'other@example.com']]);
});

test('signing in again goes to the service the account is from, and an API key has nothing to sign in to', async () => {
  for (const [i, way] of [[0, '--oauth'], [1, '--codex']]) {
    open(i);
    assert.match(element('#detail').innerHTML, /data-a="relogin"/);
    await act('relogin');
    assert.deepEqual(ran.at(-1), ['login', way, '--name', NAME]);
  }
  open(2);
  assert.doesNotMatch(element('#detail').innerHTML, /data-a="relogin"/);
});

test('the overview shows the account in use, and opens that one', () => {
  const html = element('#overviewBox').innerHTML;
  assert.equal(html.match(/data-pick=/g).length, 1);
  assert.match(html, /data-pick="claude-id"/);
  element('#overviewBox').listeners.click(target('[data-pick]', { pick: 'claude-id' }));
  assert.match(element('#detailSub').innerHTML, /Claude/);
});

test('a short message is above every page and dialog', () => {
  const css = new URL('../src/ui/css/', import.meta.url), layers = [];
  for (const file of readdirSync(css)) {
    for (const [, selector, body] of readFileSync(new URL(file, css), 'utf8').matchAll(/([^{}]+)\{([^{}]*)\}/g)) {
      const z = body.match(/z-index:\s*(\d+)/);
      if (z) layers.push([Number(z[1]), selector.replace(/\/\*[\s\S]*?\*\//g, '').trim()]);
    }
  }
  assert.equal(layers.sort((a, b) => b[0] - a[0])[0][1], '.toast');
  assert(layers.length > 5);
});
