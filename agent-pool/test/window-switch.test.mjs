// After an editor was connected: its open windows are loaded again one by one, and the extension that does it goes again.
// The windows are made up: a process id in a list, and the file that our extension would write.
import { after, test } from 'node:test';
import assert from 'node:assert/strict';
import { existsSync, mkdirSync, readdirSync, readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { createWindowSwitch } from '../src/server/window-switch.mjs';
import { throwawayFolder } from './support/cleanup.mjs';
import { until } from './support/wait.mjs';

const IDE = { id: 'vscode', name: 'VS Code', cli: '/made/up/code', program: '/made/up/', root: '/made/up/resources/app' };
const TIMES = { look: 10, answers: 150, limit: 20_000 };
// The windows: made-up ids. Their chats: ids that are alive for certain, this process and its parent, and one no computer gives.
const A = 101, B = 102, CHAT = process.pid, OTHER = process.ppid, GONE = 2 ** 30;

// The app's own server keeps it running. Here only this does: between two looks Node would find nothing left to wait for.
const running = setInterval(() => {}, 1000);
after(() => clearInterval(running));

/** @param answers false: no window ever says anything */
function world(t, { installs = true, answers = true, possible = true, chats = [], times = {}, ide = IDE } = {}) {
  const asks = join(throwawayFolder(), 'switch'), dir = join(asks, ide.id), held = [];
  const all = new Map([[7, { parent: 1, line: '/made/up/code' }]]);
  const it = { all, rest: { others: [], othersWork: false }, unknown: false, processes: () => new Map(all), chats, lists: 0 };
  const helper = {
    asks, possible,
    hold: async ({ id }) => {
      held.push(`hold ${id}`);
      // The time to answer begins with this, however slow the computer is: so it waits until a window said something.
      if (answers && installs) await until('a window answers', () => readdirSync(dir).some(name => /^\d+\.json$/.test(name)));
      it.installed = true;
      return installs;
    },
    release: ({ id }) => { held.push(`release ${id}`); },
  };
  const rest = {
    processes: async () => {
      it.lists += 1;
      return it.processes();
    },
    older: async (program, now) => (now ? it.chats.filter(pid => now.has(pid)) : it.chats),
    listedPids: async () => it.chats, unknown: async () => it.unknown, of: async () => it.rest,
  };
  const windows = createWindowSwitch({ helper, rest, times: { ...TIMES, ...times } });
  t.after(() => windows.stop());
  /** A window, with a chat from before in it. */
  const open = (pid, chat = null) => {
    all.set(pid, { parent: 7, line: '/made/up/code window' });
    if (chat) all.set(chat, { parent: pid, line: 'claude' });
    if (chat) it.chats = [...it.chats, chat];
  };
  const close = (pid, chat) => {
    all.delete(pid);
    all.delete(chat);
  };
  const says = (pid, result = 'here') => writeFileSync(join(dir, `${pid}.json`), JSON.stringify({ result }));
  const ask = () => {
    try { return JSON.parse(readFileSync(join(dir, 'ask.json'), 'utf8')); } catch { return null; }      // not asked
  };
  return Object.assign(it, { windows, held, dir, asks, open, close, says, ask });
}
const asked = w => until('it asks', () => w.ask());
const aWhile = (ms = TIMES.answers * 2) => new Promise(done => { setTimeout(done, ms); });

test('each window that is there is told what its chats do, and once none is left the extension goes', async t => {
  const w = world(t), began = Date.now();
  w.open(A, CHAT);
  const over = w.windows.start(IDE);
  assert.equal(w.windows.state(IDE.id), 'waiting');
  assert.deepEqual(w.windows.states(), { vscode: 'waiting' });
  const first = await asked(w);
  assert.deepEqual([first.root, first.windows, first.known], [IDE.root, {}, [CHAT]]);
  assert.match(first.sessions, /sessions$/);
  assert(first.at >= began && first.seen >= first.at && first.until - first.seen <= 10_000, 'it counts from when it was seen');
  w.says(A);
  await until('the window is in it', () => w.ask()?.windows[A]);
  assert.deepEqual(w.ask().windows[A], { ...w.rest, older: true });
  w.unknown = true;
  await until('it is not known what it does', () => w.ask()?.windows[A].unknown);
  w.close(A, CHAT);
  await over;
  assert.deepEqual([w.windows.state(IDE.id), w.windows.states()], [null, {}]);
  assert.deepEqual(w.held, ['hold vscode', 'release vscode']);
  assert.equal(existsSync(w.dir), false, 'nothing is asked any more');
});

test('it waits as long as a window is at work, and does not mistake it for one that is done', async t => {
  const w = world(t);
  w.open(A, CHAT);
  w.open(B, OTHER);
  const over = w.windows.start(IDE);
  await asked(w);
  w.says(A, 'at-work');
  w.says(B, 'reload');
  w.close(B, OTHER);
  await aWhile();
  assert.equal(w.windows.state(IDE.id), 'waiting');
  w.close(A, CHAT);
  await over;
  assert.equal(w.windows.state(IDE.id), null);
});

test('a window with nothing from before is not waited for, and named as such', async t => {
  const w = world(t);
  w.open(A);
  w.open(B, CHAT);
  const over = w.windows.start(IDE);
  await asked(w);
  w.says(A);
  w.says(B, 'at-work');
  await until('both are in it', () => w.ask()?.windows[A] && w.ask().windows[B]);
  assert.deepEqual([w.ask().windows[A].older, w.ask().windows[B].older], [false, true]);
  w.says(A, 'nothing');
  w.close(B, CHAT);
  await over;
  assert.equal(w.windows.state(IDE.id), null);
});

test('an editor with an agent of its own is never loaded again: it is left to the user while its older chats are open', async t => {
  const cursor = { ...IDE, id: 'cursor', name: 'Cursor' }, w = world(t, { ide: cursor });
  w.open(A, CHAT);
  await w.windows.start(cursor);
  assert.deepEqual([w.held, w.windows.state('cursor'), existsSync(w.dir)], [[], 'manual', false]);
  const none = world(t, { ide: cursor });
  none.open(A);
  await none.windows.start(cursor);
  assert.equal(none.windows.state('cursor'), null);
});

test('processes that cannot be listed at the start are asked for again', async t => {
  for (const ide of [IDE, { ...IDE, id: 'cursor' }]) {
    const w = world(t, { ide });
    w.open(A, CHAT);
    w.processes = () => null;
    const over = w.windows.start(ide);
    await until('it asked three times', () => w.lists > 2);
    assert.equal(w.windows.state(ide.id), 'waiting');
    w.processes = () => new Map(w.all);
    if (ide === IDE) {
      await asked(w);
      w.says(A, 'at-work');
      w.close(A, CHAT);
    }
    await over;
    assert.equal(w.windows.state(ide.id), ide === IDE ? null : 'manual');
  }
});

test('an editor that is closed needs nothing, and one that closes meanwhile neither', async t => {
  const w = world(t);
  w.all.clear();
  await w.windows.start(IDE);
  assert.deepEqual([w.held, w.windows.state(IDE.id)], [[], null]);
  const later = world(t);
  later.open(A, CHAT);
  const over = later.windows.start(IDE);
  await asked(later);
  later.says(A);
  later.all.clear();
  await over;
  assert.equal(later.windows.state(IDE.id), null);
});

for (const [what, options] of [['the extension cannot be installed', { installs: false }],
  ['a window has an older one that does not answer', { answers: false }]]) {
  test(`${what}: the user is told, until those chats are gone`, async t => {
    const w = world(t, options);
    w.open(A, CHAT);
    await w.windows.start(IDE);
    assert.equal(w.windows.state(IDE.id), 'manual');
    assert.equal(existsSync(w.dir), false);
  });
}

test('Windows has no such extension, nor a list of processes: the user is told while older chats are open', async t => {
  const w = world(t, { possible: false, chats: [CHAT] });
  w.processes = () => null;
  await w.windows.start(IDE);
  assert.deepEqual([w.windows.state(IDE.id), w.lists, w.held], ['manual', 0, []]);
  const gone = world(t, { possible: false, chats: [GONE] });
  await gone.windows.start(IDE);
  assert.equal(gone.windows.state(IDE.id), null);
});

test('without a chat from before there is nothing to tell', async t => {
  const w = world(t, { installs: false });
  w.open(A);
  await w.windows.start(IDE);
  assert.equal(w.windows.state(IDE.id), null);
});

test('the editor is quit before the next change: the extension of the first one goes all the same', async t => {
  const w = world(t);
  w.open(A, CHAT);
  const first = w.windows.start(IDE);
  await asked(w);
  w.says(A, 'at-work');
  await until('it is there', () => w.installed);
  w.all.clear();
  await Promise.all([first, w.windows.start(IDE)]);
  assert.deepEqual([w.held.at(-1), w.windows.state(IDE.id)], ['release vscode', null]);
  assert.equal(w.held.filter(h => h.startsWith('release')).length, 1);
});

test('after the limit it is left to the user', async t => {
  const w = world(t, { times: { limit: 300 } });
  w.open(A, CHAT);
  const over = w.windows.start(IDE);
  await asked(w);
  w.says(A, 'at-work');
  await over;
  assert.equal(w.windows.state(IDE.id), 'manual');
  assert.deepEqual(w.held, ['hold vscode', 'release vscode']);
});

test('disconnected again meanwhile: only the newer change counts', async t => {
  const w = world(t);
  w.open(A, CHAT);
  const first = w.windows.start(IDE), { at } = await asked(w);
  w.says(A, 'at-work');
  await until('it is there', () => w.installed);
  const second = w.windows.start(IDE);
  await first;
  await until('it asks anew', () => w.ask()?.at > at);
  w.says(A, 'at-work');
  assert.equal(w.windows.state(IDE.id), 'waiting');
  w.close(A, CHAT);
  await second;
  assert.equal(w.held.at(-1), 'release vscode');
  assert.equal(w.held.filter(h => h.startsWith('release')).length, 1);
});

test('a computer too busy to list its processes is asked again', async t => {
  const w = world(t);
  w.open(A, CHAT);
  const over = w.windows.start(IDE);
  await asked(w);
  w.says(A);
  w.processes = () => null;
  await aWhile();
  assert.equal(w.windows.state(IDE.id), 'waiting');
  w.processes = () => w.all;
  w.close(A, CHAT);
  await over;
  assert.equal(w.windows.state(IDE.id), null);
});

test('the app ends: nothing is asked any more, and what an earlier run asked is gone at the start', async t => {
  const w = world(t, { answers: false });
  w.open(A, CHAT);
  const over = w.windows.start(IDE);
  await asked(w);
  await w.windows.stop();
  await over;
  assert.equal(existsSync(w.asks) && readdirSync(w.asks).some(id => existsSync(join(w.asks, id, 'ask.json'))), false);
  mkdirSync(w.dir, { recursive: true });
  writeFileSync(join(w.dir, 'ask.json'), '{}');
  createWindowSwitch({ helper: { asks: w.asks }, rest: {} });
  await until('it is cleared', () => !existsSync(w.dir));
});

test('a fault is written down and never thrown', async t => {
  const said = t.mock.method(console, 'error', () => {}), w = world(t);
  w.processes = () => { throw new Error('made up'); };
  await w.windows.start(IDE);
  assert.match(said.mock.calls[0].arguments[0], /^VS Code: its open windows could not be loaded again\. made up/);
  assert.equal(w.windows.state(IDE.id), null);
});
