// Which process each Claude Code chat on this computer is open in.
//
// Two processes writing one session lose messages, so before a message from Telegram continues a chat
// (runner.mjs) the app has to know that it is not open elsewhere, or close it there when the user says so.
// Claude Code runs our SessionStart and Stop hooks in the background; a small script reports the session
// and the process it runs in, and ends.

import { chmod, readFile, rename, stat, writeFile } from 'node:fs/promises';
import { join } from 'node:path';
import { alive, clock, isIt } from './claude-processes.mjs';
import { listed, unlisted } from './open-sessions.mjs';

export const OPEN_PATH = '/hooks/agent-pool-open';
const WIN = process.platform === 'win32', MAX = 300, SOON_MS = 1000;

const SH = conf => `#!/bin/sh
# Written by Agent Pool (Settings > Telegram): says which chat is open where.
command -v curl >/dev/null 2>&1 && curl -s -m 5 -o /dev/null -K '${conf.replace(/'/g, "'\\''")}' -H "x-pid: $PPID" --data-binary @-
exit 0
`;
const PS = (url, secret) => `# Written by Agent Pool (Settings > Telegram): says which chat is open where.
try {
  $parent = (Get-CimInstance Win32_Process -Filter "ProcessId=$PID").ParentProcessId
  $ms = New-Object IO.MemoryStream; [Console]::OpenStandardInput().CopyTo($ms); $body = $ms.ToArray()
  $q = [Net.WebRequest]::Create('${url}'); $q.Method = 'POST'; $q.Timeout = 5000; $q.Proxy = $null
  $q.Headers.Add('Authorization', 'Bearer ${secret}'); $q.Headers.Add('x-pid', "$parent")
  $q.ContentLength = $body.Length; $s = $q.GetRequestStream(); $s.Write($body, 0, $body.Length); $s.Close()
  $q.GetResponse().Close()
} catch { }
exit 0
`;

/** Writes the script and returns the hooks' entry for Claude Code's settings. */
export async function openEntry({ dir, port, secret }) {
  const url = `http://127.0.0.1:${port}${OPEN_PATH}`, file = join(dir, WIN ? 'telegram-open.ps1' : 'telegram-open.sh');
  if (WIN) await writeFile(file, '\ufeff' + PS(url, secret));
  else {
    // In a file of its own: arguments can be read by other users of the computer.
    const conf = join(dir, 'telegram-open.conf');
    const lines = [`url = "${url}"`, `header = "Authorization: Bearer ${secret}"`, 'header = "content-type: application/json"'];
    await writeFile(conf, lines.join('\n') + '\n', { mode: 0o600 });
    await writeFile(file, SH(conf), { mode: 0o700 });
    await chmod(file, 0o700);
  }
  const run = WIN
    ? { command: 'powershell.exe', args: ['-NoProfile', '-NonInteractive', '-ExecutionPolicy', 'Bypass', '-File', file] }
    : { command: '/bin/sh', args: [file] };
  return { hooks: [{ type: 'command', ...run, async: true, timeout: 20 }] };
}

/** What was reported before: session id -> { pid, began }, `began` a time at which that process ran in the chat. */
async function reported(file) {
  try {
    const { mtimeMs } = await stat(file), entries = JSON.parse(await readFile(file, 'utf8'));
    // Versions before this noted no time. None of theirs is later than the file.
    return new Map(entries.map(([id, pid, began = mtimeMs]) => [id, { pid, began }]));
  } catch { return new Map(); }
}
const wait = ms => new Promise(done => { setTimeout(done, ms); });

export function createOpenChats({ dataDir }) {
  const FILE = join(dataDir, 'telegram-open.json');
  let at = null;               // promise of reported(); kept over restarts of the app
  let saving = Promise.resolve();
  const load = () => at ??= reported(FILE);
  const write = async () => {
    const entries = [...await load()].map(([id, { pid, began }]) => [id, pid, began]);
    await writeFile(FILE + '.tmp', JSON.stringify(entries), { mode: 0o600 });
    await rename(FILE + '.tmp', FILE);
  };

  /** A chat's entry in the list whose process runs: { entry, sure }, not `sure` when its process could not be looked at. */
  async function inList(id, all, how) {
    let doubtful = null;
    for (const entry of all) {
      const is = entry.id === id && await isIt(entry, how);
      if (is) return { entry, sure: true };
      if (is === null) doubtful = { entry, sure: false };
    }
    return doubtful;
  }
  /** Asks a process to end, and waits for it. */
  async function end(pid) {
    try { process.kill(pid, 'SIGTERM'); } catch { return false; }
    for (let i = 0; i < 30; i++) {
      await wait(250);
      if (WIN ? !alive(pid) : await isIt({ pid }) === false) return true;
    }
    return false;
  }
  /** Where a chat is open, { pid, sure }, or null: as Claude Code lists it itself, else as our hooks reported it. */
  async function openIn(id, how = { since: clock() }) {
    const said = (await load()).get(id), all = await listed() || [];       // before the processes are looked at
    const found = await inList(id, all, how);
    if (found) return { pid: found.entry.pid, sure: found.sure };
    if (!said?.pid || !alive(said.pid)) return null;
    // Listed with another chat now, unless that is of a process that ended.
    for (const entry of all) if (entry.pid === said.pid && await isIt(entry, how)) return null;
    const is = await isIt(said, how);
    return is === false ? null : { pid: said.pid, sure: is === true };
  }
  /** Whether a Claude Code runs that is not in the list. One that is starting, or only does something short, is not meant. */
  async function othersRun(all, how) {
    const others = await unlisted(all, how.since);
    if (!others.length || others.includes(0)) return others.length > 0;
    await wait(SOON_MS);
    const now = await listed() || [];
    for (const pid of others.filter(alive)) {
      const entry = now.find(s => s.pid === pid);
      if (!entry || await isIt(entry, how) !== true) return true;
    }
    return false;
  }
  const listing = async id => {
    const found = await inList(id, await listed() || [], { recent: true });
    return found?.sure ? found.entry : null;
  };

  return {
    async report(id, pid) {
      pid = Number(pid);
      if (!/^[0-9a-f-]{36}$/i.test(id) || !Number.isInteger(pid) || pid < 2) return;
      const began = Date.now(), known = await load();
      // A process has one chat open: after /clear or /resume the one before is no longer in it.
      for (const [other, was] of known) if (was.pid === pid && other !== id) known.set(other, { pid: 0, began });
      known.delete(id);
      known.set(id, { pid, began });
      if (known.size > MAX) known.delete(known.keys().next().value);
      saving = saving.then(write).catch(() => {});
    },
    /**
     * 'open', 'closed', 'unknown' when nothing tells, or 'unsure': the process it was open in may still run, and could not be
     * looked at. Then nothing may be started in the chat.
     */
    async state(id) {
      const seen = where => where && (where.sure ? 'open' : 'unsure');
      const how = { since: clock(), recent: true }, where = await openIn(id, how);
      if (where) return seen(where);
      if (!(await load()).has(id)) {
        const all = await listed();
        if (!all || await othersRun(all, how)) return 'unknown';
      }
      // Looking takes seconds, in which it may have been opened.
      return seen(await openIn(id, { since: clock(), recent: true })) || 'closed';
    },
    /** Whether an open chat is open in an editor. Null when the list does not tell. */
    inEditor: async id => (await listing(id))?.editor ?? null,
    listed,
    /** Its entry in the list of Claude Code, while it is open: { pid, idle, file, name }. Else null. */
    listing,
    /** Ends every process an open chat is open in. False when one does not end, or may be another one. */
    async close(id) {
      for (let where = await openIn(id); where; where = await openIn(id)) if (!where.sure || !await end(where.pid)) return false;
      return true;
    },
  };
}
