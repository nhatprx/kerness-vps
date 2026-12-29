// The Claude app's row in Settings, Connect, drawn in Node with a stand-in that only holds the values.
import { test } from 'node:test';
import assert from 'node:assert/strict';

const elements = new Map();
const blank = () => ({ innerHTML: '', classList: { add() {}, remove() {}, toggle() {} }, addEventListener() {}, focus() {} });
function element(selector) {
  if (!elements.has(selector)) elements.set(selector, blank());
  return elements.get(selector);
}
globalThis.document = { querySelector: element, querySelectorAll: () => [], addEventListener() {} };
globalThis.TOKEN = 'made-up';
let answer = null;
const asked = [];
globalThis.fetch = async (url, options) => {
  if (options?.method === 'POST') asked.push(url);
  return new Response(JSON.stringify(answer), { status: answer.status || 200 });
};
const { openClaudeApp } = await import('../src/ui/js/settings/claude-app.mjs');

async function drawn(more) {
  answer = { installed: true, state: 'none', outdated: false, managed: false, error: null, demo: false, ...more };
  await openClaudeApp();
  return element('#claudeAppRow').innerHTML;
}

test('each state has a text and the button that fits', async () => {
  for (const [more, text, button] of [
    [{}, /Uses your claude\.ai sign-in/, /"connect" >Connect</],
    [{ state: 'other' }, /Uses another gateway/, /"connect" >Connect</],
    [{ state: 'connected' }, /Opens without a sign-in/, /"disconnect">Disconnect</],
    [{ state: 'connected', outdated: true }, /New features can be turned on/, /"connect">Update<.*"disconnect">Disconnect</],
    [{ state: 'connected', outdated: true, managed: true }, /Set up by your organization/, /<div class="acts"><button data-claude-app="disconnect">/],
    [{ state: 'connected', outdated: true, demo: true }, /New features/, /<div class="acts"><button data-claude-app="disconnect">/],
    [{ installed: false }, /Not installed/, /"connect" disabled>/],
    [{ managed: true }, /Set up by your organization/, /"connect" disabled>/],
    [{ error: '<b>broken' }, /&lt;b&gt;broken/, /"connect" disabled>/],
    [{ demo: true }, /Uses your claude\.ai sign-in/, /"connect" disabled>/],
  ]) {
    const html = await drawn(more);
    assert.match(html, text);
    assert.match(html, button);
  }
});

test('a server that fails is said in the row', async () => {
  answer = { error: 'made-up failure', status: 500 };
  await openClaudeApp();
  assert.match(element('#claudeAppRow').innerHTML, /made-up failure/);
});

/** Presses Connect or Update and agrees. What the dialog said, what was asked of the server, and the message after it. */
async function pressed(more) {
  await drawn(more);
  asked.length = 0;
  const button = { dataset: { claudeApp: 'connect' } };
  const done = element('#claudeAppRow').onclick({ target: { closest: () => button } });
  const said = [element('#dlgTitle').textContent, element('#dlgOk').textContent, element('#dlgMsg').textContent];
  element('#dlgOk').onclick();
  await done;
  return { title: said[0], ok: said[1], message: said[2], asked: [...asked], toast: element('#toast').textContent };
}

test('connecting and updating each say what they do, and what is turned on', async () => {
  const connect = await pressed({}), update = await pressed({ state: 'connected', outdated: true });
  assert.deepEqual([connect.title, connect.ok, connect.asked], ['Connect the Claude app?', 'Connect', ['/api/claude-app/connect']]);
  assert.deepEqual([update.title, update.ok, update.asked], ['Update the Claude app\'s settings?', 'Update', ['/api/claude-app/connect']]);
  assert.match(connect.message, /without a sign-in.*Not available there/s);
  assert.doesNotMatch(update.message, /without a sign-in/);
  for (const { message } of [connect, update]) assert.match(message, /In every mode Claude may open any website.*iOS Simulator runs apps outside the sandbox/s);
  assert.match(connect.toast, /^Claude connected\./);
  assert.match(update.toast, /^Claude updated\./);
});
