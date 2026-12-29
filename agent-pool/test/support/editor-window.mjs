// The extension in the editor (src/editor-helper) inside a made-up editor, with a made-up computer and a moved clock.
import assert from 'node:assert/strict';
import { existsSync, mkdirSync, readFileSync, renameSync, rmSync, writeFileSync } from 'node:fs';
import Module, { createRequire } from 'node:module';
import { join } from 'node:path';
import { throwawayFolder } from './cleanup.mjs';

const require = createRequire(import.meta.url);
const SOURCE = require.resolve('../../src/editor-helper/extension.js');
export const QUIET_MS = 10_000, ID = '0f8fad5b-d9cb-469f-a165-70867728950e', TITLE = 'Fix the login page of the shop';
const PANEL = 'mainThreadWebview-claudeVSCodePanel', OPEN = 'claude-vscode.editor.open';

// The quiet time and the look every second are not waited for: the clock is moved, and the timers run faster.
const realNow = Date.now, realTimeout = globalThis.setTimeout, realLoad = Module._load;
let skew = 0, current = null;
Date.now = () => realNow() + skew;
/** Moves the clock on. */
export const later = ms => { skew += ms; };
globalThis.setTimeout = (fn, ms, ...rest) => realTimeout(fn, ms >= 400 ? ms / 40 : ms, ...rest);
Module._load = function load(request, parent, ...rest) {
  if (request === 'vscode') return current;
  if (request === './package.json' && parent?.filename === SOURCE) return { agentPool: { folder: current.switches } };
  if (request === 'node:child_process' && parent?.filename === SOURCE) return { execFile: ioreg };
  return realLoad.call(this, request, parent, ...rest);
};
// The extension asks how long the computer was not touched only on macOS, so it is run as if it were there.
const PLATFORM = Object.getOwnPropertyDescriptor(process, 'platform');
export const platform = value => Object.defineProperty(process, 'platform', { ...PLATFORM, value });

/** A made-up ioreg: `idleMs` since the computer was touched, `output` or `fails` for one that does not tell. */
function ioreg(file, args, options, done) {
  const world = current;
  assert.equal(file, '/usr/sbin/ioreg');
  world.asked += 1;
  world.onIoreg?.(world.asked);
  const out = world.output ?? `  | |   "HIDIdleTime" = ${world.idleMs * 1e6}\n`;
  setImmediate(() => done(world.fails ? new Error('ioreg') : null, world.fails ? '' : out));
}
const pause = () => new Promise(done => { realTimeout(done, 5); });

async function until(check, what) {
  const end = realNow() + 3000;
  while (!check()) {
    assert.ok(realNow() < end, `timed out waiting for ${what}`);
    await pause();
  }
}

/** Editor groups with tabs. A chat is { tab }, or null while it is only in the side bar. */
function editor() {
  const world = { looks: 0, opened: [], closed: [], shown: [], chats: {}, onOpen: null,
    closes: true, asked: 0, reloads: 0, idleMs: 3_600_000 };
  const groups = [1, 2].map(viewColumn => ({ viewColumn, tabs: [], activeTab: undefined }));
  const tabGroups = { all: groups, activeTabGroup: groups[0], close };
  const show = tab => {
    tab.group.activeTab = tab;
    tabGroups.activeTabGroup = tab.group;
  };
  const add = (label, column = 1, viewType = PANEL) => {
    const group = groups[column - 1], tab = { label, group, input: viewType ? { viewType } : {} };
    group.tabs.push(tab);
    show(tab);
    return tab;
  };
  async function close(tab) {
    if (!world.closes) return false;
    world.closed.push(tab);
    const { tabs } = tab.group;
    tabs.splice(tabs.indexOf(tab), 1);
    tab.group.activeTab = tabs.at(-1);
    for (const chat of Object.values(world.chats)) if (chat.tab === tab) chat.tab = null;
    return true;
  }
  async function executeCommand(command, id, prompt, column) {
    if (command === 'workbench.action.reloadWindow') {
      world.reloads += 1;
      return;
    }
    assert.equal(command, OPEN);
    world.opened.push({ id, column });
    const chat = world.chats[id];
    await world.onOpen?.(chat, world.opened.length);
    if (chat.sideBar) return;                            // only the side bar is shown, no tab moves
    if (chat.tab) show(chat.tab);
    else chat.tab = add(chat.label, column ?? tabGroups.activeTabGroup.viewColumn);
  }
  return Object.assign(world, { groups, add, show, commands: { executeCommand } }, {
    window: {
      tabGroups, state: { focused: false }, activeTextEditor: undefined, terminals: [],
      showTextDocument: (document, column) => {
        world.shown.push({ document, column });
        return Promise.resolve();
      },
    },
  });
}

/** An editor with the extension in it, quiet for long enough, and the folder Agent Pool asks in. */
export function start(t, { setting, remoteName } = {}) {
  const dir = throwawayFolder(), asks = join(dir, 'reopen'), list = join(dir, 'chat.json'), world = editor();
  mkdirSync(asks);
  writeFileSync(list, JSON.stringify({ status: 'idle' }));
  const program = setting === undefined ? join(dir, 'claude-in-editor.sh') : setting && join(dir, setting);
  Object.assign(world, { switches: join(dir, 'switch'), env: { appRoot: dir, remoteName } });
  world.debug = { activeDebugSession: undefined };
  world.tasks = { taskExecutions: [] };
  world.hotExit = 'onExit';
  world.keepsTerminals = true;
  world.workspace = {
    textDocuments: [], notebookDocuments: [],
    getConfiguration: section => {
      if (section === 'terminal.integrated') return { get: () => world.keepsTerminals };
      if (section === 'files') return { get: key => key === 'hotExit' ? world.hotExit : undefined };
      assert.equal(section, 'claudeCode');
      return { inspect: key => {
        world.looks += 1;
        return { globalValue: key === 'claudeProcessWrapper' ? program : undefined };
      } };
    },
  };
  current = world;
  platform('darwin');
  t.after(() => Object.defineProperty(process, 'platform', PLATFORM));
  delete require.cache[SOURCE];
  const extension = require(SOURCE);
  extension.activate();
  t.after(() => extension.deactivate());
  later(QUIET_MS + 1000);
  const answerFile = join(asks, `${ID}.answer`);
  let n = 0;
  const looked = () => {
    const from = world.looks;
    return until(() => world.looks >= from + 3, 'the extension to look');
  };
  const write = text => {
    writeFileSync(join(asks, `${ID}.tmp`), text);
    renameSync(join(asks, `${ID}.tmp`), join(asks, `${ID}.ask`));
  };
  const about = () => ({ id: ID, host: process.pid, list, titles: [TITLE], others: [], until: Date.now() + 10_000 });
  const ask = (over = {}) => write(JSON.stringify({ n: ++n, ...about(), ...over }));
  /** Another chat in the same window, with a list file of its own. */
  const other = ({ status = 'idle', rests = true, title = 'Write the release notes' } = {}) => {
    const file = join(dir, `other-${++n}.json`);
    writeFileSync(file, JSON.stringify({ status }));
    return { list: file, rests, titles: [title] };
  };
  const answer = async (over = {}) => {
    rmSync(answerFile, { force: true });
    ask(over);
    await until(() => existsSync(answerFile), 'an answer');
    const said = JSON.parse(readFileSync(answerFile, 'utf8'));
    assert.equal(said.n, over.n ?? n);
    return said.result;
  };
  return { world, dir, list, asks, answerFile, ask, write, answer, looked, other };
}

/** A chat with a tab in the second column, behind another tab, while a file is in front in the first one. */
export function chatInTab(world, label = TITLE) {
  const tab = world.add(label, 2), other = world.add('Another chat', 2), file = world.add('a.js', 1, null);
  world.chats[ID] = { tab, label };
  return { tab, other, file };
}

/** The window is in front, and the computer was touched this long ago. */
export function atTheComputer(world, idleMs = 1000) {
  world.window.state.focused = true;
  world.idleMs = idleMs;
}
