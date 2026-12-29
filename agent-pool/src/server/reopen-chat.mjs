// Has a chat opened again in its editor, by our extension there (src/editor-helper): it closes the tab and opens it anew.
// Only while the agent is at rest, since whatever runs in the chat ends with its process.

import { mkdir, readFile, rename, rm, writeFile } from 'node:fs/promises';
import { join } from 'node:path';
import { processes, rests } from './chat-process.mjs';
import { titlesOf } from './chat-titles.mjs';
import { createWindowRest } from './window-rest.mjs';

const VALID_MS = 10_000;         // the extension looks every second. Later it no longer acts on what was asked
const ANSWER_MS = 20_000;
const OPENS_MS = 30_000;         // from the answer until Claude Code has the chat
const AGAIN_MS = 4000;           // after somebody was using the editor
const LATER = ['at-work', 'in-use', 'too-late'];

function isAlive(pid) {
  try {
    return process.kill(pid, 0);
  } catch (e) { return e.code === 'EPERM'; }
}

/**
 * @param helper createEditorHelper(), or null @param openChats createOpenChats()
 * @param chats createChats(): the `file` of a chat's source() is its transcript
 */
export function createReopen({ dataDir, helper, openChats, chats }) {
  const rest = createWindowRest({ openChats, chats });
  const dir = join(dataDir, 'reopen'), asked = new Map();       // chat id -> { n, host, at, doneAt }
  const notBefore = new Map();                                  // chat id -> when it is asked for again
  const stuck = new Set();       // opened again without getting a way in: once more would not help
  const transcript = id => chats.source(id)?.file || '';
  const clear = () => rm(dir, { recursive: true, force: true }).catch(() => {});
  const cleared = clear();                                      // nothing of an earlier run is acted on
  let count = Date.now();

  async function ask(tab, host, all) {
    const n = ++count, { id, file: list } = tab, file = join(dir, `${id}.ask`);
    const own = { pid: tab.pid, file: transcript(id) };
    const about = { n, id, host, list, titles: await titlesOf(own.file), ...await rest.of(host, all, own) };
    await cleared;
    await mkdir(dir, { recursive: true, mode: 0o700 });
    await rm(join(dir, `${id}.answer`), { force: true });
    await writeFile(`${file}.tmp`, JSON.stringify({ ...about, until: Date.now() + VALID_MS }), { mode: 0o600 });
    asked.set(id, { n, host, at: Date.now(), doneAt: null });
    await rename(`${file}.tmp`, file);
  }
  async function answerTo(id, n) {
    try {
      const said = JSON.parse(await readFile(join(dir, `${id}.answer`), 'utf8'));
      return said.n === n ? said.result : null;
    } catch { return null; }       // none yet
  }
  /** Asks once the chat is at rest. False when it cannot be asked for at all. */
  async function begin(id) {
    if (Date.now() < notBefore.get(id)) return true;
    if (stuck.has(id)) return false;
    const tab = await openChats.listing(id), all = tab && await processes(), host = all?.get(tab.pid)?.parent;
    if (!host) return false;
    if (await rests(tab, all, transcript(id))) await ask(tab, host, all);
    return true;
  }
  async function goOn(id, was) {
    if (was.doneAt) {
      if (Date.now() - was.doneAt < OPENS_MS) return true;
      stuck.add(id);
      return false;
    }
    const result = await answerTo(id, was.n);
    if (!result && !isAlive(was.host)) {           // its window was loaded again for another chat
      asked.delete(id);
      return true;
    }
    if (!result) return Date.now() - was.at < ANSWER_MS;
    if (result === 'done') was.doneAt = Date.now();
    if (LATER.includes(result)) {
      asked.delete(id);
      notBefore.set(id, Date.now() + AGAIN_MS);
    }
    const goes = result === 'done' || LATER.includes(result);
    if (!goes) console.error(`A chat could not be opened again in its editor: ${result}.`);
    return goes;
  }
  /** It is open again, or no longer wanted: nothing is left that the extension could still act on. */
  async function over(id) {
    asked.delete(id);
    notBefore.delete(id);
    await Promise.all(['ask', 'answer'].map(kind => rm(join(dir, `${id}.${kind}`), { force: true })));
  }
  return {
    over,
    possible: !!helper?.possible,
    /** 'asked' until there is an answer: its tab may be closed any moment. 'opening' a while after it was opened anew. */
    phase(id) {
      const was = asked.get(id);
      if (!was) return null;
      if (!was.doneAt) return 'asked';
      return Date.now() - was.doneAt < OPENS_MS ? 'opening' : null;
    },
    /** Called again and again while the chat is open as before. False: it will not work, so the user has to do it. */
    async step({ id }) {
      const was = asked.get(id), there = helper ? helper.ready() : false;
      if (there === null && !was) return true;     // being installed
      const goes = there !== false && await (was ? goOn(id, was) : begin(id));
      if (!goes) await over(id);
      return goes;
    },
    /** The app ends, or nothing is written to agents any more. */
    stop() {
      asked.clear();
      return clear();
    },
  };
}
