// Whether a chat is open on this computer, and in which process: with real processes that are called claude.
import { after, test } from 'node:test';
import assert from 'node:assert/strict';
import childProcess, { execFileSync } from 'node:child_process';
import { chmodSync, copyFileSync, linkSync, mkdirSync, readFileSync, utimesSync, writeFileSync } from 'node:fs';
import { syncBuiltinESMExports } from 'node:module';
import { dirname, join } from 'node:path';
import { app } from './support/telegram-app.mjs';
import { AS_CLAUDE, fakeTelegram, folder, fromApp, SESSION, sleep, start, stopAll, until } from './support/telegram-rig.mjs';

const WIN = process.platform === 'win32';
const windowsOnly = { skip: !WIN && 'only different on Windows' };
const withStartTime = { skip: !WIN && process.platform !== 'linux' && 'the start time is read in another way here' };
const OTHER = '22222222-2222-4222-8222-222222222222';
after(stopAll);

// The one thing a real process cannot give: a look at the processes that runs into its time limit.
const run = childProcess.execFile, looks = { fail: false, count: 0, during: null };
childProcess.execFile = (cmd, args, options, done) => {
  looks.count++;
  looks.during?.();
  if (!looks.fail) return run(cmd, args, options, done);
  return setImmediate(done, Object.assign(new Error('Command failed'), { killed: true, code: null, signal: 'SIGTERM' }), '', '');
};
syncBuiltinESMExports();
const { createOpenChats } = await fromApp('open-chats.mjs'), { unlisted } = await fromApp('open-sessions.mjs');
const { createOpenElsewhere } = await fromApp('open-elsewhere.mjs');

let program = null;            // one copy for all: Windows looks through each new one before it runs
function copyOfNode() {
  if (program) return program;
  program = join(folder(), 'program');
  copyFileSync(process.execPath, program);
  chmodSync(program, 0o755);
  return program;
}
/** A process with the name of Claude Code. @param inside where its program is, below a throwaway folder */
async function claude(inside = 'claude-code', ms = 60_000, does = '') {
  const file = join(folder(), inside, WIN ? 'claude.exe' : 'claude');
  mkdirSync(dirname(file), { recursive: true });
  linkSync(copyOfNode(), file);
  const child = start(file, [...AS_CLAUDE, '-e', `${does}; console.log('up'); setTimeout(() => {}, ${ms});`], {
    stdio: ['ignore', 'pipe', 'inherit'], windowsHide: true });
  await new Promise(done => { child.stdout.once('data', done); });
  return child;
}
const runs = child => child.exitCode === null && child.signalCode === null;
/** When a process started, as Claude Code writes it down. */
function startOf(pid) {
  if (!WIN) return readFileSync(`/proc/${pid}/stat`, 'utf8').split(') ')[1].split(' ')[19];
  return execFileSync('powershell.exe', ['-NoProfile', '-Command', `(Get-Process -Id ${pid}).StartTime.ToFileTimeUtc()`],
    { encoding: 'utf8' }).trim();
}
const known = process.env.CLAUDE_CONFIG_DIR;
/** Settings of Claude Code of its own, with this list of open chats. */
function world(t, entries = []) {
  const dir = folder();
  mkdirSync(join(dir, 'sessions'));
  const list = entry => writeFileSync(join(dir, 'sessions', `${entry.pid}.json`), JSON.stringify({ sessionId: SESSION, ...entry }));
  entries.forEach(list);
  process.env.CLAUDE_CONFIG_DIR = dir;
  t.after(() => {
    looks.fail = false;
    looks.during = null;
    if (known === undefined) delete process.env.CLAUDE_CONFIG_DIR;
    else process.env.CLAUDE_CONFIG_DIR = known;
  });
  return { dir, list, chats: createOpenChats({ dataDir: dir }) };
}

test('a look that takes too long does not make an open chat a closed one', async t => {
  const child = await claude(), { chats } = world(t);
  await chats.report(SESSION, child.pid);
  looks.fail = true;
  assert.equal(await chats.state(SESSION), 'unsure');
  assert.equal(await chats.close(SESSION), false, 'not said to be closed');
  assert(runs(child));
  looks.fail = false;
  await sleep(20);
  assert.equal(await chats.state(SESSION), 'open');
  child.kill('SIGKILL');
  await until('its end', () => !runs(child));
  looks.fail = true;
  assert.equal(await chats.state(SESSION), 'closed', 'one that ended needs no look');
  assert.equal(await chats.state(OTHER), 'unknown', 'one that nothing is known of');
});

test('the same for a chat in the list of Claude Code', async t => {
  const child = await claude(), { chats } = world(t, [{ pid: child.pid, startedAt: Date.now() }]);
  looks.fail = true;
  assert.equal(await chats.state(SESSION), 'unsure');
  assert.equal(await chats.close(SESSION), false);
  assert(runs(child));
});

test('the Claude desktop app is not Claude Code', windowsOnly, async t => {
  const apps = await Promise.all(['WindowsApps/Claude_1.2.3.0_x64__abc/app', 'AnthropicClaude/app-1.2.3'].map(at => claude(at)));
  const code = await claude('Claude/claude-code/2.1.0'), others = await unlisted([]);
  assert.deepEqual(apps.map(a => others.includes(a.pid)), [false, false]);
  assert(others.includes(code.pid), 'the one that the app brings along is');
  const { chats } = world(t, [{ pid: apps[0].pid, startedAt: Date.now() }]);
  await chats.report(OTHER, apps[1].pid);
  assert.notEqual(await chats.state(SESSION), 'open');
  assert.equal(await chats.state(OTHER), 'closed');
  assert.deepEqual([await chats.close(SESSION), await chats.close(OTHER)], [true, true]);
  assert(apps.every(runs), 'and it is never ended');
});

test('a file left behind, whose process id is that of another Claude Code now', withStartTime, async t => {
  const child = await claude(), started = startOf(child.pid), before = String(BigInt(started) - (WIN ? 600_000_000n : 100n));
  const { chats, list } = world(t, [{ pid: child.pid, procStart: before, startedAt: Date.now() }]);
  assert.equal(await chats.state(SESSION) === 'open', false);
  assert.equal(await chats.close(SESSION), true, 'open nowhere');
  assert(runs(child), 'the other one was not ended');
  assert((await unlisted(await chats.listed())).includes(child.pid) || !WIN, 'the other one is not hidden by it');
  list({ pid: child.pid, procStart: started, startedAt: Date.now() });
  assert.equal(await chats.state(SESSION), 'open', 'its own file');
  assert.equal((await chats.listing(SESSION)).pid, child.pid);
  assert.equal(await chats.close(SESSION), true);
  await until('its end', () => !runs(child), 3000);
});

test('without the start time, one that began after the file or the report is another one', windowsOnly, async t => {
  const child = await claude(), hour = 3_600_000;
  const { chats, dir, list } = world(t, [{ pid: child.pid, startedAt: Date.now() - hour }]);
  assert.notEqual(await chats.state(SESSION), 'open');
  list({ pid: child.pid, sessionId: OTHER, startedAt: Date.now() - hour });
  const file = join(dir, 'telegram-open.json'), then = new Date(Date.now() - hour);
  writeFileSync(file, JSON.stringify([[SESSION, child.pid]]));             // as versions before this wrote it
  utimesSync(file, then, then);
  const later = createOpenChats({ dataDir: dir });
  assert.equal(await later.state(SESSION), 'closed');
  assert.equal(await later.close(SESSION), true);
  assert(runs(child));
  await later.report(SESSION, child.pid);
  assert.equal(await later.state(SESSION), 'open', 'reported now, and the entry of another chat is of a process that ended');
  await until('the report is written', () => JSON.parse(readFileSync(file, 'utf8'))[0]?.length === 3);
  assert.equal(await createOpenChats({ dataDir: dir }).state(SESSION), 'open', 'after a restart of the app');
});

test('a Claude Code that only does something short does not make a chat unknown', async t => {
  const { chats, list } = world(t);
  for (const pid of await unlisted([])) list({ pid, sessionId: OTHER });       // those of this computer
  await claude('claude-code', 700);
  assert.equal(await chats.state(SESSION), 'closed');
  await claude();
  assert.equal(await chats.state(SESSION), 'unknown', 'one that stays');
});

test('a chat that is opened while the processes are looked at is not a closed one', async t => {
  const { chats, list } = world(t);
  for (const pid of await unlisted([])) list({ pid, sessionId: OTHER });       // those of this computer
  const child = await claude();
  looks.during = () => list({ pid: child.pid, startedAt: Date.now() });
  assert.equal(await chats.state(SESSION), 'open');
});

test('a look from before the clock was set back is not taken for a new one', windowsOnly, async t => {
  await unlisted([]);
  t.mock.method(Date, 'now', () => new Date().getTime() - 3_600_000);
  const child = await claude();
  assert((await unlisted([])).includes(child.pid));
});

test('a helper that a listed Claude Code started from its own program is not another chat', async t => {
  const HELPER = "require('child_process').spawn(process.execPath, [...process.execArgv.slice(0, 2), '-e', 'process.stdin.resume()'])";
  const child = await claude('claude-code', 60_000, HELPER);
  const { chats, list } = world(t), before = await unlisted([{ pid: child.pid, began: Date.now() }]);
  // It is called claude only once it has begun to run.
  await until('the helper is there, and left out',
    async () => (await unlisted([])).filter(pid => pid !== child.pid).length === before.length + 1);
  list({ pid: child.pid, sessionId: OTHER, startedAt: Date.now() });
  for (const pid of before) list({ pid, sessionId: OTHER });       // others of this computer
  assert.equal(await chats.state(SESSION), 'closed');
});

test('thirty questions at once take two looks at most, one that is asked again none, and one of a chat that is open nowhere one', windowsOnly, async t => {
  const child = await claude(), { chats } = world(t, [{ pid: child.pid, startedAt: Date.now() }]);
  await sleep(50);
  looks.count = 0;
  const all = await Promise.all(Array.from({ length: 30 }, () => createOpenChats({ dataDir: folder() }).state(SESSION)));
  assert.deepEqual([new Set(all), looks.count <= 2], [new Set(['open']), true], `${looks.count} looks`);
  looks.count = 0;
  assert.equal(await chats.state(SESSION), 'open');
  assert.equal(looks.count, 0);
  await chats.report(OTHER, process.pid);
  for (const id of [OTHER, '33333333-3333-4333-8333-333333333333']) {
    await sleep(50);
    looks.count = 0;
    assert.notEqual(await chats.state(id), 'open');
    assert(looks.count <= 1, `${looks.count} looks`);
  }
  looks.fail = true;
  looks.count = 0;
  assert.equal(await chats.state('33333333-3333-4333-8333-333333333333'), 'unknown');
  assert.equal(looks.count, 1, 'one that fails is not tried again for the same question');
});

test('a chat that may be open is asked about, also when it was seen closed before, and never written to beside it', () => {
  const { asks } = createOpenElsewhere({});
  assert.deepEqual([asks('unsure', false, false), asks('unsure', 'closed', false), asks('unsure', false, true)], [true, true, true]);
  assert.throws(() => asks('unsure', true, false), /could not be told whether .* still open/);
  assert.deepEqual([asks('open', 'closed'), asks('open', true), asks('unknown', false), asks('unknown', false, true)], [true, false, true, false]);
  assert.deepEqual([asks('unknown', 'closed'), asks('unknown', true), asks('closed', false)], [false, false, false]);
});

const psOnly = { skip: WIN && 'a script stands in for ps' };
test('a message to a chat that may be open: asked, and not sent while that cannot be told', psOnly, async () => {
  const tg = await fakeTelegram(), a = await app(tg), child = await claude();
  writeFileSync(a.at('bin/ps'), '#!/bin/sh\nkill -9 $$\n');
  chmodSync(a.at('bin/ps'), 0o755);
  writeFileSync(a.at('data/telegram-open.json'), JSON.stringify([[SESSION, child.pid]]));
  tg.say('hello');
  tg.press(tg.button(await tg.wait(/cannot tell whether this chat is open/), /send now/));
  await tg.wait(/Not sent: it could not be told/);
  assert.equal(a.runs().length, 0, 'nothing ran beside it');
  child.kill('SIGKILL');
  await until('its end', () => !runs(child));
  tg.say('again');
  await tg.wait(/ANSWER to again/);
});
