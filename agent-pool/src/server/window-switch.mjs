// An editor was connected, or taken off the pool: has its windows with chats from before loaded again, by our extension
// there, so that nobody has to do it. Each once its chats rest and nobody is at work in it. New chats need none of this.

import { mkdir, readFile, readdir, rename, rm, writeFile } from 'node:fs/promises';
import { join } from 'node:path';
import { isUnder } from './chat-process.mjs';
import { isRunning } from './editors.mjs';
import { sessionsFolder } from './open-sessions.mjs';

const LOOK_MS = 3000;
const VALID_MS = 10_000;         // what was seen of a window counts this long
const ANSWERS_MS = 30_000;       // by then every window that has the extension has said that it is there, also on a busy computer
const LIMIT_MS = 3_600_000;
/** The others come with an agent of their own, which would end with the window, and nothing tells whether it works. The same goes
 *  for one the user added to these, such as Copilot or Cline: only the time that nobody touched the window speaks for it. */
const LOADED_AGAIN = new Set(['vscode', 'vscode-insiders', 'vscodium']);

/** @param helper createEditorHelper() @param rest createWindowRest() */
export function createWindowSwitch({ helper, rest, times = { look: LOOK_MS, answers: ANSWERS_MS, limit: LIMIT_MS } }) {
  const jobs = new Map();        // id of an editor -> { state: 'waiting' or 'manual', at, chats: processes of the older ones }
  const holding = new Set();     // ids of the editors that got the extension for this
  let cleared = rm(helper.asks, { recursive: true, force: true }).catch(() => {});      // nothing of an earlier run is acted on
  let stopped = false;
  const pause = ms => new Promise(done => { setTimeout(done, ms).unref(); });
  const dirOf = ide => join(helper.asks, ide.id);

  async function ask(dir, about) {
    await writeFile(join(dir, 'ask.tmp'), JSON.stringify(about), { mode: 0o600 });
    await rename(join(dir, 'ask.tmp'), join(dir, 'ask.json'));
  }
  /** The windows that said they are there and still are: { pid, done: nothing in it is from before }. */
  async function present(dir, all) {
    const names = await readdir(dir).catch(() => []), pids = names.map(name => Number(name.match(/^(\d+)\.json$/)?.[1]));
    return Promise.all(pids.filter(pid => all.has(pid)).map(async pid => {
      const said = await readFile(join(dir, `${pid}.json`), 'utf8').then(JSON.parse).catch(() => null);
      return { pid, done: said?.result === 'nothing' };
    }));
  }
  async function restOf(pid, all, older) {
    if (await rest.unknown(pid, all)) return { unknown: true };
    return { ...await rest.of(pid, all), older: older.some(chat => isUnder(all, chat, pid)) };
  }
  /** Until no window is left with a chat from before. @returns the older chats that are still open */
  async function goOn(ide, job, current) {
    const end = Date.now() + times.limit, dir = dirOf(ide);
    let soonest = Infinity, older = [];
    for (let held = null; current() && Date.now() < end; await pause(times.look)) {
      const seen = Date.now(), known = await rest.listedPids();           // before all else: a later one is noticed there
      const all = await rest.processes();
      if (!all) continue;                                                 // the computer is too busy to tell
      if (!isRunning(ide, all)) return [];
      older = await rest.older(ide.program, all, job.at);
      const there = await present(dir, all);
      if (Date.now() > soonest && there.every(w => w.done)) return older;
      const windows = Object.fromEntries(await Promise.all(there.map(async ({ pid }) => [pid, await restOf(pid, all, older)])));
      if (!current()) break;
      await ask(dir, { root: ide.root, at: job.at, seen, until: seen + VALID_MS, known, sessions: sessionsFolder(), windows });
      if (held === null) {
        holding.add(ide.id);
        held = await helper.hold(ide);                                    // the question is there when the extension starts
      }
      if (!held) return older;
      if (soonest === Infinity) soonest = Date.now() + times.answers;
    }
    return older;
  }
  /** Where no window can be loaded again: the chats the user has to do it for. */
  async function byHand(ide, job, current) {
    if (!helper.possible) return rest.older(ide.program, null, job.at);   // nothing there tells which editor one is in
    const end = Date.now() + times.limit;
    let all = await rest.processes();
    for (; !all && current() && Date.now() < end; all = await rest.processes()) await pause(times.look);
    return all ? rest.older(ide.program, all, job.at) : [];
  }
  async function run(ide, job, current) {
    if (!ide.program) return [];
    if (!helper.possible || !ide.cli || !LOADED_AGAIN.has(ide.id)) return byHand(ide, job, current);
    await cleared;
    await rm(dirOf(ide), { recursive: true, force: true });
    await mkdir(dirOf(ide), { recursive: true, mode: 0o700 });
    return goOn(ide, job, current);
  }
  const state = id => {
    const job = jobs.get(id);
    if (job?.state !== 'manual') return job?.state ?? null;
    return job.chats.some(isAlive) ? 'manual' : null;
  };
  return {
    state,
    /** Never rejects. Asked again for an editor, it begins anew. */
    async start(ide) {
      const job = { state: 'waiting', at: Date.now(), chats: [] }, current = () => !stopped && jobs.get(ide.id) === job;
      jobs.set(ide.id, job);
      try {
        job.chats = await run(ide, job, current);
      } catch (e) {
        console.error(`${ide.name}: its open windows could not be loaded again. ${e.message}`);
      }
      if (!current()) return;
      job.state = 'manual';
      cleared = rm(dirOf(ide), { recursive: true, force: true }).catch(() => {});
      await cleared;
      if (holding.delete(ide.id)) helper.release(ide);                    // not waited for: it runs the editor's own program
    },
    /** { id of an editor: its state }, those with one. */
    states: () => Object.fromEntries([...jobs.keys()].map(id => [id, state(id)]).filter(([, now]) => now)),
    /** The app ends: no window is loaded again without it. */
    stop() {
      stopped = true;
      return rm(helper.asks, { recursive: true, force: true }).catch(() => {});
    },
  };
}
function isAlive(pid) {
  try {
    return process.kill(pid, 0);
  } catch (e) { return e.code === 'EPERM'; }
}
