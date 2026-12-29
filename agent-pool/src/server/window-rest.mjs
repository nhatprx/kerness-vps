// Whether the window of an editor can be loaded again: what its chats and agents do now. Whatever runs in it would end.

import { access, readdir } from 'node:fs/promises';
import { homedir } from 'node:os';
import { dirname, join } from 'node:path';
import { codexRuns, codexWrites, isUnder, processes, rests } from './chat-process.mjs';
import { titlesOf } from './chat-titles.mjs';

const CODEX_MS = 10 * 60_000;    // a turn without an answer that nothing was heard of for longer is over
const CLAUDE = /[\\/]claude(\.exe)?(\s|$)|anthropic\.claude-code|claude-code[\\/]cli\.js/i;

/** The transcript of a chat the app does not know: in the folder of its project. '' when it has none yet. */
async function lookFor(id) {
  const projects = join(process.env.CLAUDE_CONFIG_DIR || join(homedir(), '.claude'), 'projects');
  for (const name of await readdir(projects).catch(() => [])) {
    const file = join(projects, name, `${id}.jsonl`);
    if (await access(file).then(() => true, () => false)) return file;
  }
  return '';
}

function isAlive(pid) {
  try {
    return process.kill(pid, 0);
  } catch (e) { return e.code === 'EPERM'; }
}

/**
 * @param openChats `listed()` gives the open chats, or null @param chats createChats()
 * @param looks whether somebody else has `chats` look again and again. If not, it is done here each time
 */
export function createWindowRest({ openChats, chats, looks = true }) {
  /** Whether Codex is at work in an editor. It would end with the window, and in which window it is, is not known. */
  async function codexWorks() {
    if (!looks && !await chats.scan().then(() => true, () => false)) return true;        // not known
    const known = chats.list().filter(c => c.agent === 'Codex' && c.where === 'IDE' && Date.now() - c.lastSeen < CODEX_MS);
    const last = await Promise.all(known.map(async c => c.active || (await chats.conversation(c.id))?.turns.at(-1)));
    return last.some(turn => turn === true || turn && !turn.answer && !turn.stopped);
  }
  return {
    /**
     * @param host the window's process @param all processes()
     * @param own { pid, file }: a chat that is not one of the others, with its transcript
     * @returns { others, othersWork }: its chats, old and new (a tab can hold several, and two can have one name)
     */
    async of(host, all, own = null) {
      const open = (await openChats.listed() || []).filter(o => isUnder(all, o.pid, host));
      const others = await Promise.all(open.filter(o => o.pid !== own?.pid).map(async other => {
        const beside = own?.file ? join(dirname(own.file), `${other.id}.jsonl`) : await lookFor(other.id);
        const file = chats.source(other.id)?.file || beside;
        return { list: other.file, rests: await rests(other, all, file), titles: await titlesOf(file) };
      }));
      return { others, othersWork: codexRuns(all, host) || await codexWrites() || await codexWorks() };
    },
    /** Whether a Claude Code runs in it that is not in the list of open chats, so that nobody knows what it does. */
    async unknown(host, all) {
      const open = await openChats.listed() || [];
      // One in the list can have a program of ours above it, and what it started below it.
      const inList = pid => open.some(o => o.pid === pid || isUnder(all, pid, o.pid) || isUnder(all, o.pid, pid));
      return [...all].some(([pid, { line }]) => CLAUDE.test(line) && isUnder(all, pid, host) && !inList(pid));
    },
    /**
     * The processes of the chats that are open in an editor since before `at`.
     * @param program where the editor runs from @param all processes(), or null: then those of any editor
     */
    async older(program, all, at) {
      const old = (await openChats.listed() || []).filter(o => o.editor === true && !(o.began >= at) && isAlive(o.pid));
      if (!all) return old.map(o => o.pid);
      const inside = pid => {
        for (let up = all.get(pid)?.parent; all.has(up); up = all.get(up).parent) if (all.get(up).line.startsWith(program)) return true;
        return false;
      };
      return old.map(o => o.pid).filter(inside);
    },
    /** The processes of all chats in the list, those that ended included. */
    listedPids: async () => (await openChats.listed() || []).map(o => o.pid),
    processes,
  };
}
