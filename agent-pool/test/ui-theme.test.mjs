// The theme of the page and of the desktop window: which one is chosen, remembered and shown. In Node, with stand-ins.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { runInNewContext } from 'node:vm';
import { ROOT } from './support/app-server.mjs';

const first = readFileSync(join(ROOT, 'src/ui/js/first-theme.js'), 'utf8');
let opened = 0;

/** What a browser gives the page. `stored: undefined` is a browser that remembers nothing yet, `blocked` one that never does. */
function browser({ stored, light = false, blocked = false }) {
  const kept = new Map(stored === undefined ? [] : [['ap.theme', stored]]);
  const refuse = () => { throw new Error('SecurityError'); };
  const system = { matches: light, addEventListener: (_, run) => { system.changed = run; } };
  const buttons = ['system', 'light', 'dark'].map(choice => ({
    dataset: { choice }, on: false,
    classList: { toggle(_, on) { this.owner.on = on; } },
    setAttribute(_, pressed) { this.pressed = pressed; },
  }));
  for (const b of buttons) b.classList.owner = b;
  const group = {}, root = { dataset: {} }, window = { addEventListener: (_, run) => { window.stored = run; } };
  return {
    kept, system, group, root, buttons, window,
    localStorage: {
      getItem: blocked ? refuse : key => kept.get(key) ?? null,
      setItem: blocked ? refuse : (key, value) => kept.set(key, String(value)),
      removeItem: blocked ? refuse : key => kept.delete(key),
    },
    matchMedia: () => system,
    document: { documentElement: root, querySelector: () => group, querySelectorAll: () => buttons },
    theme: () => root.dataset.theme,
    chosen: () => buttons.filter(b => b.on && b.pressed).map(b => b.dataset.choice).join(),
    click: choice => group.onclick({ target: { closest: () => buttons.find(b => b.dataset.choice === choice) } }),
  };
}
/** Opens the page: first the script before the first paint, whose result is kept as `painted`, then the module. */
async function open(options) {
  const b = browser(options);
  runInNewContext(first, { localStorage: b.localStorage, matchMedia: b.matchMedia, document: b.document });
  b.painted = b.theme();
  Object.assign(globalThis, { localStorage: b.localStorage, matchMedia: b.matchMedia, document: b.document, window: b.window });
  if (options.desktop) b.window.agentPoolDesktop = { setTheme: choice => options.desktop.push(choice) };
  await import(`../src/ui/js/base/theme.mjs?${++opened}`);
  return b;
}

test('the first paint and the page agree, whatever is stored', async () => {
  for (const light of [true, false]) {
    const system = light ? 'light' : 'dark';
    for (const [stored, theme, chosen] of [
      [undefined, system, 'system'], ['light', 'light', 'light'], ['dark', 'dark', 'dark'],
      ['system', system, 'system'], ['', system, 'system'], ['<b>purple</b>', system, 'system'],
    ]) {
      const b = await open({ stored, light });
      assert.deepEqual([b.painted, b.theme(), b.chosen()], [theme, theme, chosen], `${stored} on a ${system} computer`);
    }
  }
});

test('a choice shows at once and is remembered; "system" is forgotten again', async () => {
  const b = await open({ light: false });
  b.click('light');
  assert.deepEqual([b.theme(), b.chosen(), b.kept.get('ap.theme')], ['light', 'light', 'light']);
  b.click('system');
  assert.deepEqual([b.theme(), b.chosen(), b.kept.has('ap.theme')], ['dark', 'system', false]);
  b.group.onclick({ target: { closest: () => null } });   // between the buttons
  assert.equal(b.chosen(), 'system');
});

test('with storage blocked the page opens in the theme of the system, and a choice lasts while it is open', async () => {
  const b = await open({ light: true, blocked: true });
  assert.deepEqual([b.painted, b.theme(), b.chosen()], ['light', 'light', 'system']);
  b.click('dark');
  assert.deepEqual([b.theme(), b.chosen()], ['dark', 'dark']);
});

test('the system changes while the page is open: followed, unless a theme is chosen', async () => {
  const b = await open({ light: false });
  const change = light => {
    b.system.matches = light;
    b.system.changed();
  };
  change(true);
  assert.equal(b.theme(), 'light');
  b.click('light');
  change(false);
  assert.equal(b.theme(), 'light');
  b.click('system');
  assert.equal(b.theme(), 'dark');
});

test('a choice in another tab is taken over, and so is a cleared storage; other values change nothing', async () => {
  const b = await open({ light: true });
  b.kept.set('ap.theme', 'dark');
  b.window.stored({ key: 'ap.main' });
  assert.equal(b.theme(), 'light');
  b.window.stored({ key: 'ap.theme' });
  assert.deepEqual([b.theme(), b.chosen()], ['dark', 'dark']);
  b.kept.clear();
  b.window.stored({ key: null });
  assert.deepEqual([b.theme(), b.chosen()], ['light', 'system']);
});

test('the desktop app is told the choice at the start and after each change', async () => {
  const told = [], b = await open({ stored: 'light', desktop: told });
  b.click('system');
  b.click('dark');
  assert.deepEqual(told, ['light', 'system', 'dark']);
});

