// Dragging an account to another place, in Node with a stand-in for the page: cards of 80 px with 8 px between them.
import { test } from 'node:test';
import assert from 'node:assert/strict';

const listeners = {}, listen = (type, fn) => { listeners[type] = fn; };
const classes = () => ({ add() {}, remove() {}, toggle() {}, contains: () => false });
const TOP = 100;
let scrolled = 0;
const areaOf = i => ({ top: TOP + i * 88 - scrolled, bottom: TOP + i * 88 + 80 - scrolled });
const cards = [0, 1, 2, 3].map(i => {
  const card = { dataset: { i: String(i) }, marks: new Set(), getBoundingClientRect: () => areaOf(i) };
  card.classList = { add: name => card.marks.add(name), remove: (...names) => names.forEach(name => card.marks.delete(name)) };
  card.closest = () => card;
  return card;
});
const marked = () => cards.filter(card => card.marks.has('drop-before') || card.marks.has('drop-after'));
const panel = {}, plain = {
  getBoundingClientRect: () => ({ bottom: TOP - 4 }), parentElement: panel,
  addEventListener: listen, classList: classes(), dataset: {}, style: {}, textContent: '',
};
globalThis.document = {
  addEventListener: listen, querySelector: () => plain,
  querySelectorAll: selector => (selector.includes('drop-') ? marked() : cards),
};
globalThis.TOKEN = 'made-up';
globalThis.localStorage = { getItem: () => null, setItem() {} };
let names = ['a', 'b', 'c', 'd'];
const saved = [];
globalThis.fetch = async (path, options) => {
  if (path === '/api/accounts/order') saved.push(JSON.parse(options.body).accounts.map(a => a.name).join(''));
  return new Response(JSON.stringify({ up: true, accounts: names.map((name, index) => ({ index, name })) }));
};
const { loadOverview } = await import('../src/ui/js/base/pool-state.mjs');
const { isDragging, placeAt } = await import('../src/ui/js/accounts/account-order.mjs');

const event = more => ({ preventDefault() {}, dataTransfer: { setData() {} }, ...more });
/** @returns the order that was saved, or null @param y where it is let go */
async function drag(from, y) {
  await loadOverview();
  saved.length = 0;
  listeners.dragstart(event({ target: cards[from] }));
  listeners.dragover(event({ clientY: y }));
  const line = cards.map(card => [...card.marks].filter(mark => mark !== 'dragging').join()).join('|');
  listeners.drop(event({ clientY: y }));
  listeners.dragend(event());
  assert.equal(isDragging(), false);
  assert.deepEqual(marked(), [], 'no line is left');
  return { saved: saved[0] ?? null, line };
}

test('a card goes to the top from anywhere on the first card, and from anywhere over the list', async () => {
  for (const y of [0, TOP - 30, TOP - 1, TOP, TOP + 20, TOP + 79]) {
    assert.deepEqual(await drag(2, y), { saved: 'cabd', line: 'drop-before|||' }, `let go at ${y}`);
  }
});

test('a card goes to the end from anywhere on the last card, and from anywhere below the list', async () => {
  for (const y of [areaOf(3).top, areaOf(3).bottom, 2000]) {
    assert.deepEqual(await drag(1, y), { saved: 'acdb', line: '|||drop-after' }, `let go at ${y}`);
  }
});

test('between two cards it goes between them, and near its own place it stays', async () => {
  assert.equal((await drag(3, areaOf(0).bottom + 4)).saved, 'adbc');
  assert.equal((await drag(0, areaOf(1).bottom + 4)).saved, 'bacd');
  for (const y of [areaOf(1).bottom + 4, areaOf(2).top + 40, areaOf(2).bottom + 4]) {
    assert.deepEqual(await drag(2, y), { saved: null, line: '|||' }, `let go at ${y}`);
  }
});

test('every place can be reached from every other', () => {
  const areas = names.map((_, i) => areaOf(i));
  for (const from of names.keys()) for (const to of names.keys()) assert.equal(placeAt(areas, from, areas[to].top + 40, TOP - 4), to);
});

test('what is dragged over the page otherwise is left alone', () => {
  let stopped = false;
  for (const type of ['dragover', 'drop']) listeners[type]({ clientY: 0, preventDefault() { stopped = true; } });
  assert.equal(stopped, false);
});

test('in a list that is scrolled, over it is the top as well, and that comes into sight', async () => {
  scrolled = 200;                       // the first two cards are behind what is over the list
  for (const y of [0, 20, TOP - 5]) {
    panel.scrollTop = 200;
    assert.deepEqual(await drag(3, y), { saved: 'dabc', line: 'drop-before|||' }, `let go at ${y}`);
    assert.equal(panel.scrollTop, 0);
  }
  panel.scrollTop = 200;
  assert.equal((await drag(3, areaOf(2).top + 40)).saved, 'abdc');
  assert.equal(panel.scrollTop, 200, 'inside the list it stays where it is');
  scrolled = 0;
});

test('Escape, or letting go outside the window, changes nothing', async () => {
  await loadOverview();
  saved.length = 0;
  listeners.dragstart(event({ target: cards[2] }));
  listeners.dragover(event({ clientY: 0 }));
  listeners.dragend(event());
  assert.deepEqual([saved, isDragging(), marked()], [[], false, []]);
});

test('accounts that changed during the drag: nothing is moved, and it is said', async () => {
  await loadOverview();
  saved.length = 0;
  listeners.dragstart(event({ target: cards[3] }));
  names = ['a', 'c', 'd'];
  await loadOverview();
  listeners.drop(event({ clientY: 0 }));
  assert.deepEqual([saved, isDragging()], [[], false]);
  assert.match(plain.textContent, /changed meanwhile/);
  names = ['a', 'b', 'c', 'd'];
});
