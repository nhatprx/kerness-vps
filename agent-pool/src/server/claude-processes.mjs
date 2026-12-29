// The processes of Claude Code on this computer, and whether one is still the process that was written down once: ids of
// processes are used again. A look that fails tells nothing, which is never taken for "it is not there".

import { execFile } from 'node:child_process';
import { readFile } from 'node:fs/promises';
import { performance } from 'node:perf_hooks';

const WIN = process.platform === 'win32';
const ASK_MS = 5000, LOOK_MS = 15_000;     // starting PowerShell alone takes a second, and far longer on a busy computer
const RECENT_MS = 30_000;
const SAME_MS = 50, SLACK_MS = 2000;
/** The Claude desktop app, whose program has the same name. The Claude Code it brings along is in another folder. */
const APP = WIN ? /\\WindowsApps\\Claude_[^\\]*\\app\\claude\.exe$|\\AnthropicClaude\\(app-[^\\]+\\)?claude\.exe$/i
  : /\/Claude\.app\/Contents\/(MacOS|Frameworks)\/|(^|\s|\/)claude-desktop\s*$/;

/** The time for `since`, in ms. The clock of the computer can be set back, and an old look would pass for a new one. */
export const clock = () => performance.now();

/** What a program says, '' when it found nothing. Null when it could not be asked, or not in time. */
const ask = (cmd, args, options) => new Promise(done => {
  execFile(cmd, args, { timeout: ASK_MS, windowsHide: true, maxBuffer: 4e6, ...options }, (e, out) => {
    done(e && typeof e.code !== 'number' ? null : String(out));
  });
});

export function alive(pid) {
  try {
    process.kill(pid, 0);
    return true;
  } catch (e) {
    return e.code === 'EPERM';
  }
}

// Windows: all of them with one PowerShell. `end` tells that nothing is missing. Only CIM knows the parents, and it can fail.
const LIST = `$ErrorActionPreference = 'Stop'
$parents = @{}
try {
  Get-CimInstance Win32_Process -Filter "Name='claude.exe'" -Property ProcessId,ParentProcessId -OperationTimeoutSec 5 |
    ForEach-Object { $parents[[int]$_.ProcessId] = $_.ParentProcessId }
} catch { }
foreach ($p in [Diagnostics.Process]::GetProcessesByName('claude')) {
  $at = 0; $file = ''
  try { $at = $p.StartTime.ToFileTimeUtc() } catch { }
  try { $file = $p.MainModule.FileName } catch { }
  [Console]::WriteLine("$($p.Id)|$([int]$parents[$p.Id])|$at|$file")
}
[Console]::WriteLine('end')`;
const FILETIME = /^1[34]\d{16}$/;           // 100 ns since 1601. Claude Code writes down the same
const toMs = filetime => Number(BigInt(filetime) / 10_000n) - 11_644_473_600_000;

let last = null, failedAt = -1;            // { found, at, date }: the last look that told something, and when the last that did not began
let running = null, next = null;           // { at, done }: a look that is under way, and the promise of the one after it
async function lookNow(at) {
  const date = Date.now();
  const out = await ask('powershell.exe', ['-NoProfile', '-NonInteractive', '-Command', LIST], { timeout: LOOK_MS });
  if (!out || !/^end\s*$/m.test(out)) {
    failedAt = at;
    return null;
  }
  const lines = [...out.matchAll(/^(\d+)\|(\d+)\|(\d+)\|(.*?)\r?$/gm)];
  const found = new Map(lines.map(([, pid, parent, start, file]) => [Number(pid), {
    pid: Number(pid), parent: Number(parent), at: FILETIME.test(start) ? toMs(start) : null, app: APP.test(file),
  }]));
  last = { found, at, date };
  return found;
}
/** Map of pid -> { pid, parent, at, app }, or null: as a look that began at `since` or later saw them. Those who ask together share it. */
function look(since) {
  if (last?.at >= since) return last.found;
  if (failedAt >= since) return null;
  if (running?.at >= since) return running.done;
  if (running) {
    return next ??= running.done.then(() => {
      next = null;
      return look(since);
    });
  }
  const at = clock();
  running = { at, done: lookNow(at).finally(() => { running = null; }) };
  return running.done;
}
/** Whether a process that was found is the one written down. Null when nothing tells. */
function isThat(one, { started, began }) {
  if (!one || one.app) return false;
  if (!one.at) return null;
  if (FILETIME.test(started)) return Math.abs(one.at - toMs(started)) <= SAME_MS;
  return Number.isFinite(began) ? one.at <= began + SLACK_MS : null;
}
async function isItOnWindows(known, since, recent) {
  if (last && Math.abs(Date.now() - last.date - (clock() - last.at)) < SLACK_MS) {       // else the clock was set
    const was = isThat(last.found.get(known.pid), known);
    if (was && recent && clock() - last.at < RECENT_MS) return true;
    // It ran before that look, which did not find it: it has ended, and never comes back.
    if (was === false && known.began < last.date) return false;
  }
  const found = await look(since);
  return found && isThat(found.get(known.pid), known);
}

/** macOS notes when a process started as `ps` says it, Linux in ticks since the computer did. */
async function startedThen({ pid, started }) {
  if (process.platform === 'linux' && /^\d+$/.test(started || '')) {
    const stat = await readFile(`/proc/${pid}/stat`, 'utf8').catch(() => null);
    if (!stat) return alive(pid) ? null : false;
    return stat.slice(stat.lastIndexOf(')') + 2).split(' ')[19] === started;
  }
  if (process.platform !== 'darwin' || !/^\w{3} \w{3} /.test(started || '')) return true;
  const out = await ask('ps', ['-o', 'lstart=', '-p', String(pid)], { env: { ...process.env, TZ: 'UTC', LC_ALL: 'C' } });
  return out === null ? null : Math.abs(Date.parse(`${out.trim()} UTC`) - Date.parse(`${started} UTC`)) <= 2000;
}
async function isItElsewhere(known) {
  const out = await ask('ps', ['-o', 'stat=,comm=', '-p', String(known.pid)]);
  if (out === null) return null;
  // Z: it has ended, and only its parent has not taken note yet.
  return !/^\s*Z/.test(out) && /claude/i.test(out) && !APP.test(out) && startedThen(known);
}

/**
 * Whether a Claude Code that was written down still runs: true, false, or null when that cannot be told now.
 * @param known { pid, started, began }: when it started as Claude Code noted it, and a time at which it ran
 * @param since look at the processes no earlier than this @param recent a yes may be older, up to 30 seconds. Never
 *        before a process is ended
 */
export async function isIt(known, { since = clock(), recent = false } = {}) {
  if (!alive(known.pid)) return false;
  return WIN ? isItOnWindows(known, since, recent) : isItElsewhere(known);
}

/** Every process of Claude Code that is not one of `known`, nor a helper that one of those started, such as the one it searches
 *  with. When that cannot be told, one that stands for them: [0]. */
export async function othersThan(known, since = clock()) {
  if (WIN) {
    const found = await look(since);
    if (!found) return [0];
    const isKnown = one => known.some(k => k.pid === one.pid && isThat(one, k) !== false);
    const isHelper = (one, above) => above?.at <= one.at && isKnown(above);
    const others = [...found.values()].filter(one => !one.app && !isKnown(one) && !isHelper(one, found.get(one.parent)));
    return others.map(one => one.pid);
  }
  const out = await ask('ps', ['-xo', 'pid=,ppid=,comm=']);
  if (!out) return [0];
  const found = [...out.matchAll(/^\s*(\d+)\s+(\d+)\s+(?:.*\/)?claude\s*$/gm)], isKnown = pid => known.some(k => k.pid === Number(pid));
  return found.filter(([, pid, parent]) => !isKnown(pid) && !isKnown(parent)).map(([, pid]) => Number(pid));
}
