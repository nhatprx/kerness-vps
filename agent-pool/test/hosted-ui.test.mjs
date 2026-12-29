// What the page of a server does differently: a sign-in is carried over by hand, a device is told how to reach the VPS.
// The modules run in Node with a stand-in for the page that only holds the values.
import { test } from 'node:test';
import assert from 'node:assert/strict';

const elements = new Map();
function element(selector) {
  if (!elements.has(selector)) {
    const listeners = {};
    elements.set(selector, {
      hidden: false, disabled: false, checked: false, value: '', textContent: '', innerHTML: '', dataset: {}, style: {}, listeners,
      classList: { add() {}, remove() {}, toggle() {}, contains: () => false },
      addEventListener(name, run) { listeners[name] = run; },
      insertAdjacentHTML() {}, focus() {}, replaceChildren() {},
    });
  }
  return elements.get(selector);
}
const copied = { refuse: false, box: null, texts: [] };
globalThis.document = {
  documentElement: { dataset: { hosted: '' } }, querySelector: element, querySelectorAll: () => [], addEventListener() {},
  createElement: () => ({ style: {}, select() { copied.box = this; }, remove() { copied.box = null; } }),
  body: { append() {} },
  execCommand(name) {
    if (name !== 'copy' || copied.refuse) return false;
    copied.texts.push(copied.box.value);
    return true;
  },
};
Object.defineProperty(globalThis, 'navigator', { value: {}, configurable: true });       // http:// has no clipboard
globalThis.window = { addEventListener() {} };
globalThis.TOKEN = 'made-up';
globalThis.localStorage = { getItem: () => null, setItem() {} };
const answers = { '/api/run': { id: '1' }, '/api/remote': { hostname: null, devices: [] } };
let asked = [];
globalThis.fetch = async (path, options) => {
  asked.push([path, options.body && JSON.parse(options.body)]);
  return new Response(JSON.stringify(answers[path] || {}), { status: 200 });
};
const streams = [];
globalThis.EventSource = class {
  constructor(address) { streams.push(Object.assign(this, { address })); }
  close() {}
  say(message) { this.onmessage({ data: JSON.stringify(message) }); }
};

await import('../src/ui/js/accounts/add-account.mjs');
await import('../src/ui/js/settings/settings-page.mjs');
const { drawNewKey, showNewKey } = await import('../src/ui/js/settings/device-key.mjs');
const { drawRemote } = await import('../src/ui/js/settings/remote-view.mjs');
const { telegramHtml } = await import('../src/ui/js/settings/telegram-view.mjs');
const { copy } = await import('../src/ui/js/base/toast.mjs');

const settled = () => new Promise(resolve => setTimeout(resolve, 20));
async function signIn(kind) {
  element('#btnAdd').onclick();
  element('#kinds').onclick({ target: { closest: () => ({ dataset: { k: kind } }) } });
  await settled();
  return streams.at(-1);
}
async function paste(text) {
  element('#wzPaste').value = text;
  await element('#wzPasteSend').onclick();
}

test('Claude is always signed in to with a code, and a wrong one is called that', async () => {
  const stream = await signIn('oauth');
  assert.deepEqual(asked.at(-1), ['/api/run', { args: ['login', '--token'] }]);
  stream.say({ t: 'Authorization URL:\n  https://claude.example.com/oauth/authorize?state=x\n\nPaste authorization code (or full callback URL): ' });
  assert.equal(element('#wzLinkBox').hidden, false);
  assert.equal(element('#wzPasteBox').hidden, false);
  assert.match(element('#wzPasteLabel').textContent, /code the sign-in page shows/);
  await paste('wrong');
  stream.say({ t: 'OAuth login failed: made up\n' });
  stream.say({ exit: 1 });
  assert.equal(element('#wzTitle').textContent, 'That code did not work');
  assert.deepEqual([element('#wzNext').textContent, element('#wzNext').hidden], ['Try again', false]);
});

test('a sign-in that failed before anything was pasted is not blamed on the code', async () => {
  (await signIn('oauth')).say({ exit: 1 });
  assert.equal(element('#wzTitle').textContent, 'Could not add the account');
});

test('Codex asks for the address, and says why one was not taken', async () => {
  const stream = await signIn('codex'), question = 'Paste the address here (or wait for the browser): ';
  assert.deepEqual(asked.at(-1), ['/api/run', { args: ['login', '--codex'] }]);
  assert.match(element('#wzWaitText').textContent, /a page that does not load.*copy the address of that page and paste it below/);
  assert.doesNotMatch(element('#wzWaitText').textContent, /by itself|vps-connect/, 'nothing brings the address back');
  assert.match(element('#wzPasteLabel').textContent, /address of the page that does not load/);
  stream.say({ t: `Open this URL to sign in (on any device):\nhttps://auth.example.com/oauth/authorize?x\n\n${question}` });
  assert.equal(element('#wzPasteNote').hidden, true);
  await paste('http://localhost:1455/auth/callback?code=a&state=old');
  stream.say({ t: 'That address is from a different sign-in attempt\n' });
  stream.say({ t: question });
  assert.equal(element('#wzPasteNote').hidden, false);
  assert.equal(element('#wzPasteNote').textContent, 'That address is from a different sign-in attempt');
  assert.equal(element('#wzPasteBox').hidden, false);
  assert.match(element('#wzWaitText').textContent, /does not load/, 'it says again what to do');
  await paste('http://localhost:1455/auth/callback?code=a&state=new');
  assert.equal(element('#wzPasteNote').hidden, true);
  stream.say({ t: 'Added account "a"\n' });
  stream.say({ exit: 0 });
  assert.equal(element('#wzTitle').textContent, 'Account added');
});

test('the text for a new device has the address for where it is', () => {
  showNewKey({ name: 'Laptop', key: 'apd-made-up' });
  drawNewKey(null);
  const box = element('#rmNewKey');
  const press = (selector, dataset) => box.listeners.click({ target: { closest: s => (s === selector ? { dataset } : null) } });
  assert.match(box.innerHTML, /http:\/\/localhost:8789&quot;/);
  assert(!box.innerHTML.includes('data-rm-way="name"'), 'no address of its own yet');
  press('[data-rm-way]', { rmWay: 'vps' });
  assert.match(box.innerHTML, /http:\/\/127\.0\.0\.1:3466&quot;/);
  press('[data-rm-way]', { rmWay: 'project' });
  press('[data-rm-tab]', { rmTab: 'codex' });
  assert.match(box.innerHTML, /base_url = &quot;http:\/\/localhost:3466\/backend-api\/codex&quot;/);
  drawNewKey('pool.example.com');
  assert.match(box.innerHTML, /localhost:3466/, 'the choice stays');
  press('[data-rm-way]', { rmWay: 'name' });
  assert.match(box.innerHTML, /https:\/\/pool\.example\.com\/backend-api\/codex/);
  drawNewKey(null);
  assert.match(box.innerHTML, /http:\/\/localhost:8789/, 'a name that is gone is not offered');
});

test('devices are always there, and the address once there is one', () => {
  const r = { installed: false, signedIn: false, tunnel: null, enabled: false, connected: false, hostname: null, devices: [], log: '' };
  drawRemote(r, false);
  assert.equal(element('#rmDevSect').hidden, false);
  assert.equal(element('#rmStatus').innerHTML, '');
  drawRemote({ ...r, enabled: true, connected: true, hostname: 'pool.example.com' }, false);
  assert.match(element('#rmStatus').innerHTML, /On · <code>https:\/\/pool\.example\.com</);
});

test('Telegram says what does not work there', () => {
  for (const t of [{ linked: false, bot: null }, { linked: true, bot: 'b', chatName: 'me', chats: [] }]) {
    const html = telegramHtml(t);
    assert.match(html, /Writing to agents and answering their prompts is not possible here/);
    assert.doesNotMatch(html, /this computer|hooks to/);
  }
});

test('copying works on http:// too', async () => {
  copy('a key');
  await settled();
  assert.deepEqual([copied.texts, element('#toast').textContent], [['a key'], 'Copied']);
  copied.refuse = true;
  copy('a key');
  await settled();
  assert.equal(element('#toast').textContent, 'Could not copy');
});

test('opening Connect does not look for editors', async () => {
  asked = [];
  element('#settingsTabs').onclick({ target: { closest: () => ({ dataset: { tab: 'connect' } }) } });
  await settled();
  assert.deepEqual(asked.map(([path]) => path), ['/api/remote']);
});
