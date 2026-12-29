// Claude Code's own list of the chats that are open on this computer: a file for each process, in the folder `sessions` of
// its settings. Versions before that have none, so whether every running Claude Code is in it is looked at too.

import { readFile, readdir } from 'node:fs/promises';
import { homedir } from 'node:os';
import { join } from 'node:path';
import { othersThan } from './claude-processes.mjs';

/** Where that list is. */
export const sessionsFolder = () => join(process.env.CLAUDE_CONFIG_DIR || join(homedir(), '.claude'), 'sessions');

/**
 * [{ pid, id, editor, started, began, idle, file, name }], those of processes that ended without tidying up included.
 * Null when there is no such list.
 */
export async function listed() {
  let names;
  try { names = await readdir(sessionsFolder()); } catch { return null; }
  const all = await Promise.all(names.filter(n => /^\d+\.json$/.test(n)).map(async n => await read(n) ?? sleep(50).then(() => read(n))));
  return all.filter(Boolean);
}
const sleep = ms => new Promise(done => { setTimeout(done, ms); });
async function read(name) {
  try {
    const file = join(sessionsFolder(), name);
    const { pid, sessionId, entrypoint, procStart, startedAt, status, name: title } = JSON.parse(await readFile(file, 'utf8'));
    if (!Number.isInteger(pid) || typeof sessionId !== 'string') return null;
    const editor = entrypoint ? /vscode/i.test(entrypoint) : null;
    return { pid, id: sessionId, editor, started: procStart, began: startedAt, idle: status === 'idle', file, name: title };
  } catch { return null; }         // being written, or just gone
}
/** The processes of Claude Code that are not in the list. When that cannot be told, one that stands for them: [0]. */
export const unlisted = (all, since) => othersThan(all, since);
