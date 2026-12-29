// What the page's modules set on their elements, run in Node with a stand-in that only holds the values.
import { test } from 'node:test';
import assert from 'node:assert/strict';

const elements = new Map();
function element(selector) {
  if (!elements.has(selector)) {
    elements.set(selector, {
      hidden: false, disabled: false, value: '', textContent: '', dataset: {}, style: {},
      classList: { add() {}, remove() {}, toggle() {}, contains: () => false },
      addEventListener() {}, insertAdjacentHTML() {}, focus() {},
    });
  }
  return elements.get(selector);
}
globalThis.document = { querySelector: element, querySelectorAll: () => [], addEventListener() {} };
globalThis.TOKEN = 'made-up';
globalThis.localStorage = { getItem: () => null, setItem() {} };
// No server: the overview never arrives. A command cannot be started unless a test gives `run` another answer.
const answer = (body, status = 200) => Promise.resolve(new Response(JSON.stringify(body), { status }));
const refuse = () => answer({ error: 'made-up failure' }, 500);
let run = refuse, asked = [];
globalThis.fetch = (path, options) => {
  asked.push([path, options.body && JSON.parse(options.body)]);
  if (path === '/api/run') return run();
  return /\/(stdin|kill)$/.test(path) ? answer({}) : new Promise(() => {});
};
const streams = [];
globalThis.EventSource = class {
  constructor(address) {
    Object.assign(this, { address, closed: false });
    streams.push(this);
  }
  close() { this.closed = true; }
  say(message) { this.onmessage({ data: JSON.stringify(message) }); }
};

await import('../src/ui/js/accounts/add-account.mjs');
await import('../src/ui/js/settings/settings-page.mjs');

const click = selector => element(selector).onclick();
const choose = kind => element('#kinds').onclick({ target: { closest: () => ({ dataset: { k: kind } }) } });
const settled = () => new Promise(resolve => setTimeout(resolve, 100));

test('"Try again" works after an unfilled form was left with Back', async () => {
  for (const form of ['api', 'longlived']) {
    for (const way of ['oauth', 'codex', 'token']) {
      click('#btnAdd');
      choose(form);
      assert.equal(element('#wzNext').disabled, true, `${form} is empty`);
      click('#wzBack');
      choose(way);
      await settled();
      const next = element('#wzNext');
      assert.deepEqual([next.textContent, next.hidden, next.disabled], ['Try again', false, false], `${form}, then ${way}`);
      click('#btnCloseDrawer');
    }
  }
});

test('Connect warns that the proxy is off before the first overview', () => {
  element('#connectWarn').hidden = true;   // as the page starts
  element('#settingsTabs').onclick({ target: { closest: () => ({ dataset: { tab: 'connect' } }) } });
  assert.equal(element('#connectWarn').hidden, false);
});

const OUTPUT = { t: 'Open https://example.com/oauth and paste the code. API key:\n' };
// What the wizard shows; none of it may change because of a job of an earlier opening.
const shown = () => ['#drawer h3', '#wzNext', '#wzLinkBox', '#wzPasteBox', '#wzTitle', '#wzLink'].map(name => {
  const { textContent, hidden, disabled, href } = element(name);
  return { name, textContent, hidden, disabled, href };
});
const sent = () => asked.filter(([path]) => path.endsWith('/stdin'));
const killed = () => asked.filter(([path]) => path.endsWith('/kill')).map(([path]) => path);
const overviews = () => asked.filter(([path]) => path === '/api/overview').length;

async function begin(way, id) {
  run = () => answer({ id });
  click('#btnAdd');
  choose(way);
  if (way === 'api') {
    element('#wzKey').value = 'sk-ant-made-up-key';
    click('#wzNext');
  }
  await settled();
  return streams.at(-1);
}
function fresh() {
  click('#btnCloseDrawer');
  asked = [];
  for (const name of ['#wzLinkBox', '#wzPasteBox']) element(name).hidden = true;
  element('#wzLink').href = '';
  element('#wzTitle').textContent = '';
}
// An ended job changes nothing on the page, but the overview is asked for, as it may have added an account.
function endsUnseen(stream) {
  const before = shown(), overviewsBefore = overviews();
  stream.say(OUTPUT);
  stream.say({ exit: 1 });
  assert.deepEqual(shown(), before);
  assert.deepEqual(sent(), []);
  assert.equal(stream.closed, true);
  assert.equal(overviews(), overviewsBefore + 1);
}

test('closed and reopened during a sign-in: the old job does not reach the new wizard', async () => {
  fresh();
  const old = await begin('api', 'old-1');
  click('#btnCloseDrawer');
  assert.deepEqual(killed(), ['/api/jobs/old-1/kill']);
  click('#btnAdd');
  endsUnseen(old);
});

test('the same with another way chosen: a form with a typed key, then a running sign-in', async () => {
  fresh();
  const old = await begin('api', 'old-2');
  click('#btnCloseDrawer');
  click('#btnAdd');
  choose('api');
  element('#wzKey').value = 'sk-ant-made-up-key';
  endsUnseen(old);
  assert.equal(element('#wzKey').value, 'sk-ant-made-up-key');

  const older = await begin('oauth', 'old-3');
  click('#btnCloseDrawer');
  const current = await begin('codex', 'new-3');
  endsUnseen(older);
  current.say(OUTPUT);
  assert.equal(element('#wzLinkBox').hidden, false, 'the current job is still followed');
  current.say({ exit: 0 });
  assert.equal(element('#wzTitle').textContent, 'Account added');
});

test('closed before the start was answered: the job is stopped and left alone', async () => {
  for (const reopened of [false, true]) {
    fresh();
    let reply;
    run = () => new Promise(resolve => { reply = resolve; });
    click('#btnAdd');
    choose('oauth');
    click('#btnCloseDrawer');
    if (reopened) await begin('codex', 'new-4');
    const before = shown();
    reply(new Response('{"id":"late-4"}'));
    await settled();
    assert.deepEqual(killed(), ['/api/jobs/late-4/kill']);
    assert.deepEqual(shown(), before);
    endsUnseen(streams.find(s => s.address.includes('late-4') && !s.closed));
  }
});

test('closed before a refused start was answered: nothing is shown', async () => {
  fresh();
  let reply;
  run = () => new Promise(resolve => { reply = resolve; });
  click('#btnAdd');
  choose('oauth');
  click('#btnCloseDrawer');
  click('#btnAdd');
  const before = shown();
  reply(new Response('{"error":"made-up failure"}', { status: 500 }));
  await settled();
  assert.deepEqual(shown(), before);
});
