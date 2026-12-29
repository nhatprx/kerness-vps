// Asking our editor extension to open a chat again.
import { after, test } from 'node:test';
import assert from 'node:assert/strict';
import { spawn, spawnSync } from 'node:child_process';
import { once } from 'node:events';
import { existsSync } from 'node:fs';
import { mkdir, readFile, stat, utimes, writeFile } from 'node:fs/promises';
import { dirname, join } from 'node:path';
import { codexRuns, processes } from '../src/server/chat-process.mjs';
import { createReopen } from '../src/server/reopen-chat.mjs';
import { stopAll, throwawayFolder, track } from './support/cleanup.mjs';

const WIN = { skip: process.platform === 'win32' && 'the feature is off on Windows: it looks for processes with ps' };
const ID = '11111111-1111-4111-8111-111111111111';
const BESIDE = '22222222-2222-4222-8222-222222222222', UNKNOWN = '33333333-3333-4333-8333-333333333333';
after(stopAll);

process.env.CODEX_HOME = throwawayFolder();        // never the user's own Codex
const IDLE = 'setInterval(() => {}, 1000)';
// The shell reads from a pipe of the chat's process, so it ends with that process at the latest.
const SHELL = `
const shell = require('node:child_process').spawn('/bin/sh', ['-c', 'read line; exit 0'], { stdio: ['pipe', 'ignore', 'ignore'] });
shell.on('spawn', () => process.stdout.write('runs'));
shell.on('exit', () => process.stdout.write('ended'));
process.stdin.on('data', () => shell.stdin.end('x\\n'));
${IDLE}`;
const chatProcess = (code = IDLE) => track(spawn(process.execPath, ['-e', code], { stdio: ['pipe', 'pipe', 'inherit'] }));

/** createReopen() with a helper and a listing of the test's own; `made` is changed by a test as it goes. */
function setup(code, dataDir = throwawayFolder()) {
  const child = chatProcess(code), transcript = join(dataDir, `${ID}.jsonl`);
  const tab = { pid: child.pid, id: ID, idle: true, file: join(dataDir, 'listed.json') };
  const made = { ready: true, tab, others: [], known: [], turns: [], files: { [ID]: transcript } };
  const reopen = createReopen({
    dataDir, helper: { possible: true, ready: () => made.ready },
    openChats: { listing: async () => made.tab, listed: async () => [made.tab, ...made.others] },
    chats: {
      source: id => made.files[id] ? { file: made.files[id] } : null,
      list: () => made.known, conversation: async () => ({ turns: made.turns }),
    },
  });
  const file = kind => join(dataDir, 'reopen', `${ID}.${kind}`);
  const there = () => [existsSync(file('ask')), existsSync(file('answer'))];
  const asked = async () => JSON.parse(await readFile(file('ask'), 'utf8'));
  const answer = (n, result) => writeFile(file('answer'), JSON.stringify({ n, result }));
  const step = () => reopen.step({ id: ID });
  return { reopen, child, made, dataDir, transcript, file, there, asked, answer, step };
}
const fakeDate = t => t.mock.timers.enable({ apis: ['Date'], now: Date.now() });
const titled = (file, type, field, title) => writeFile(file, `${JSON.stringify({ type, [field]: title })}\n`);

test('an idle chat is asked for: who, by which process, its title and how long this holds, readable only by the user', WIN, async t => {
  fakeDate(t);
  const s = setup();
  await titled(s.transcript, 'ai-title', 'aiTitle', 'from the transcript');
  assert.equal(s.reopen.phase(ID), null);
  assert.equal(await s.step(), true);
  assert.equal(s.reopen.phase(ID), 'asked');
  const { n, ...ask } = await s.asked();
  assert.equal(Number.isInteger(n), true);
  assert.deepEqual(ask, {
    id: ID, host: process.pid, list: s.made.tab.file, titles: ['from the transcript'], others: [], othersWork: false,
    until: Date.now() + 10_000,
  });
  assert.equal((await stat(s.file('ask'))).mode & 0o777, 0o600);
  assert.equal((await stat(dirname(s.file('ask')))).mode & 0o777, 0o700);
  assert.equal(existsSync(`${s.file('ask')}.tmp`), false);
});

test('the other chats of the same window are told, with their title and whether they rest', WIN, async () => {
  const s = setup(), beside = chatProcess(), unknown = chatProcess();
  const elsewhere = join(throwawayFolder(), 'beside.jsonl');
  s.made.files[BESIDE] = elsewhere;
  await titled(elsewhere, 'custom-title', 'customTitle', 'beside');
  await titled(join(s.dataDir, `${UNKNOWN}.jsonl`), 'last-prompt', 'lastPrompt', 'next to the own transcript');
  s.made.others = [
    { pid: beside.pid, id: BESIDE, idle: true, file: 'beside.json' },
    { pid: unknown.pid, id: UNKNOWN, idle: false, file: 'unknown.json' },
    { pid: process.pid, id: 'of another window', idle: true, file: 'other.json' },
  ];
  assert.equal(await s.step(), true);
  assert.deepEqual((await s.asked()).others, [
    { list: 'beside.json', rests: true, titles: ['beside'] },
    { list: 'unknown.json', rests: false, titles: ['next to the own transcript'] },
  ]);
});

test('another chat that was started through our program is one of the same window too', WIN, async () => {
  const s = setup(), code = `const c = require('node:child_process').spawn(process.execPath, ['-e', 'process.stdin.resume()'],
    { stdio: ['pipe', 'ignore', 'ignore'] }); c.on('spawn', () => process.stdout.write(String(c.pid))); ${IDLE}`;
  const between = chatProcess(code), pid = Number((await once(between.stdout, 'data'))[0]);
  s.made.others = [{ pid, id: BESIDE, idle: false, file: 'beside.json' }];
  assert.equal(await s.step(), true);
  assert.deepEqual((await s.asked()).others, [{ list: 'beside.json', rests: false, titles: [] }]);
});

const CODEX = { id: 'c', agent: 'Codex', where: 'IDE', active: false };
for (const [what, chat, turns, works] of [
  ['answers just now', { active: true }, [], true],
  ['has not answered yet', {}, [{ user: 'x' }], true],
  ['has answered', {}, [{ user: 'x', answer: 'y' }], false],
  ['was stopped', {}, [{ user: 'x', stopped: true }], false],
  ['was not heard of for long', { lastSeen: 0 }, [{ user: 'x' }], false],
  ['runs in a terminal', { where: 'CLI', active: true }, [], false],
]) {
  test(`a Codex that ${what}: ${works ? 'told' : 'not told'} as one at work`, WIN, async () => {
    const s = setup();
    s.made.known = [{ ...CODEX, lastSeen: Date.now(), ...chat }];
    s.made.turns = turns;
    await s.step();
    assert.equal((await s.asked()).othersWork, works);
  });
}

test('a Codex in the window that runs a command is at work, wherever its requests go', () => {
  const all = (...lines) => new Map(lines.map(([pid, parent, line]) => [pid, { parent, line }]));
  const codex = [20, 10, '/x/bin/codex app-server'];
  assert.equal(codexRuns(all(codex), 10), false);
  assert.equal(codexRuns(all(codex, [30, 20, '/usr/bin/sandbox-exec -p x'], [40, 30, 'sleep 3']), 10), true, 'zsh -c gives way to a plain command');
  assert.equal(codexRuns(all(codex, [30, 20, 'npm test']), 11), false, 'in another window');
});

test('a process that has ended and is only still listed is not counted', WIN, async () => {
  // python3 leaves its child uncleared; its own line comes once that child has ended.
  const script = 'import subprocess,time\np=subprocess.Popen(["true"])\ntime.sleep(1)\nprint(p.pid,flush=True)\ntime.sleep(60)';
  const parent = track(spawn('python3', ['-I', '-c', script], { stdio: ['ignore', 'pipe', 'inherit'] }));
  const dead = Number(String((await once(parent.stdout, 'data'))[0]));
  assert.match(spawnSync('ps', ['-o', 'stat=', '-p', String(dead)], { encoding: 'utf8' }).stdout, /Z/, 'still listed');
  const all = await processes();
  assert.deepEqual([all.has(parent.pid), all.has(dead)], [true, false]);
});

test('a Codex that wrote to its chat within the last minute is at work, also one the pool does not know', WIN, async t => {
  const home = throwawayFolder(), before = process.env.CODEX_HOME, now = new Date(), two = n => String(n).padStart(2, '0');
  const day = join(home, 'sessions', String(now.getFullYear()), two(now.getMonth() + 1), two(now.getDate())), chat = join(day, 'rollout.jsonl');
  process.env.CODEX_HOME = home;
  t.after(() => { process.env.CODEX_HOME = before; });
  await mkdir(day, { recursive: true });
  await writeFile(chat, '');
  const first = setup();
  await first.step();
  assert.equal((await first.asked()).othersWork, true);
  await utimes(chat, new Date(0), new Date(0));
  const second = setup();
  await second.step();
  assert.equal((await second.asked()).othersWork, false);
});

test('opened again without getting a way in: not opened a second time for the next message', WIN, async t => {
  fakeDate(t);
  const s = setup();
  await s.step();
  await s.answer((await s.asked()).n, 'done');
  await s.step();
  t.mock.timers.tick(31_000);
  assert.equal(await s.step(), false);
  assert.equal(await s.step(), false);
  assert.deepEqual(s.there(), [false, false]);
});

test('a window that is gone before it answered is not waited for', WIN, async () => {
  const between = chatProcess(`const c = require('node:child_process').spawn(process.execPath, ['-e', 'setTimeout(() => {}, 20000)'],
    { stdio: 'ignore', detached: true }); c.on('spawn', () => process.stdout.write(String(c.pid))); ${IDLE}`);
  const pid = Number((await once(between.stdout, 'data'))[0]), s = setup();
  s.made.tab.pid = pid;
  try {
    await s.step();
    assert.equal(s.reopen.phase(ID), 'asked');
    between.kill('SIGKILL');
    await once(between, 'exit');
    assert.equal(await s.step(), true);
    assert.equal(s.reopen.phase(ID), null);
  } finally { process.kill(pid, 'SIGKILL'); }
});

test('a chat that is not idle is not asked for, and it is tried again', WIN, async () => {
  const s = setup();
  s.made.tab.idle = false;
  assert.equal(await s.step(), true);
  assert.equal(await s.step(), true);
  assert.deepEqual([existsSync(s.file('ask')), s.reopen.phase(ID)], [false, null]);
  s.made.tab.idle = true;
  assert.equal(await s.step(), true);
  assert.equal(existsSync(s.file('ask')), true);
});

test('a command of the agent that still runs in a shell holds the question back', WIN, async () => {
  const s = setup(SHELL);
  assert.equal(String((await once(s.child.stdout, 'data'))[0]), 'runs');
  assert.equal(await s.step(), true);
  assert.equal(existsSync(s.file('ask')), false);
  const ended = once(s.child.stdout, 'data');
  s.child.stdin.write('end');
  assert.equal(String((await ended)[0]), 'ended');
  assert.equal(await s.step(), true);
  assert.equal(existsSync(s.file('ask')), true);
});

test('the shell in which Claude Code watches the files for git does not hold it back', WIN, async () => {
  const watch = SHELL.replace("'read line; exit 0']", "'read line; exit 0', 'sh', 'git', 'fsmonitor--daemon', 'run']");
  assert.notEqual(watch, SHELL);
  const s = setup(watch);
  await once(s.child.stdout, 'data');
  assert.equal(await s.step(), true);
  assert.equal(existsSync(s.file('ask')), true);
});

test('an agent in the background that wrote within the last minute holds the question back', WIN, async () => {
  const s = setup(), dir = join(s.dataDir, ID, 'subagents'), agent = join(dir, 'agent-1.jsonl');
  await mkdir(dir, { recursive: true });
  await writeFile(agent, '{}\n');
  const wrote = async ago => utimes(agent, new Date(Date.now() - ago), new Date(Date.now() - ago));
  await wrote(50_000);
  assert.equal(await s.step(), true);
  assert.equal(existsSync(s.file('ask')), false);
  await wrote(70_000);
  assert.equal(await s.step(), true);
  assert.equal(existsSync(s.file('ask')), true);
});

test('a shell that was not given a command does not hold it back', WIN, async () => {
  const bare = SHELL.replace("['-c', 'read line; exit 0']", '[]');
  assert.notEqual(bare, SHELL);
  const s = setup(bare);
  await once(s.child.stdout, 'data');
  assert.equal(await s.step(), true);
  assert.equal(existsSync(s.file('ask')), true);
});

test('it cannot be asked for: no helper, not listed, or its process is gone', WIN, async () => {
  const s = setup();
  s.made.ready = false;
  assert.equal(await s.step(), false);
  s.made.ready = true;
  const { tab } = s.made;
  s.made.tab = null;
  assert.equal(await s.step(), false);
  s.made.tab = tab;
  const gone = once(s.child, 'exit');
  s.child.kill('SIGKILL');
  await gone;
  assert.equal(await s.step(), false);
  assert.equal(existsSync(s.file('ask')), false);
});

test('without a helper it is not possible at all', async () => {
  const reopen = createReopen({ dataDir: throwawayFolder(), helper: null, openChats: {}, source: () => null });
  assert.equal(reopen.possible, false);
  assert.equal(await reopen.step({ id: ID }), false);
  assert.equal(setup().reopen.possible, true);
});

test('while the helper is being installed nothing is asked, and it is tried again', WIN, async () => {
  const s = setup();
  s.made.ready = null;
  assert.equal(await s.step(), true);
  assert.deepEqual([existsSync(s.file('ask')), s.reopen.phase(ID)], [false, null]);
  s.made.ready = true;
  assert.equal(await s.step(), true);
  assert.equal(existsSync(s.file('ask')), true);
});

test('a helper that goes away takes the question with it', WIN, async () => {
  const s = setup();
  await s.step();
  s.made.ready = false;
  assert.equal(await s.step(), false);
  assert.deepEqual([s.there(), s.reopen.phase(ID)], [[false, false], null]);
});

for (const result of ['at-work', 'in-use', 'too-late']) {
  test(`the answer ${result}: asked again only after 4 s, with a new number`, WIN, async t => {
    fakeDate(t);
    const s = setup();
    await s.step();
    const first = (await s.asked()).n;
    await s.answer(first, result);
    assert.equal(await s.step(), true);
    assert.equal(s.reopen.phase(ID), null);
    t.mock.timers.tick(3000);
    assert.equal(await s.step(), true);
    assert.equal((await s.asked()).n, first);
    t.mock.timers.tick(2000);
    assert.equal(await s.step(), true);
    assert.notEqual((await s.asked()).n, first);
    assert.equal(existsSync(s.file('answer')), false, 'the old answer is gone');
  });
}

for (const result of ['unsaved', 'failed', 'not-closed']) {
  test(`the answer ${result}: it will not work, and nothing is left to act on`, WIN, async () => {
    const s = setup();
    await s.step();
    await s.answer((await s.asked()).n, result);
    assert.equal(await s.step(), false);
    assert.deepEqual([s.there(), s.reopen.phase(ID)], [[false, false], null]);
  });
}

test('an answer to an earlier question is ignored, and no answer within 20 s means it will not work', WIN, async t => {
  fakeDate(t);
  const s = setup();
  await s.step();
  const { n } = await s.asked();
  await s.answer(n - 1, 'failed');
  t.mock.timers.tick(19_000);
  assert.equal(await s.step(), true);
  t.mock.timers.tick(2000);
  assert.equal(await s.step(), false);
  assert.deepEqual([s.there(), s.reopen.phase(ID)], [[false, false], null]);
});

test('done: it is opening for 30 s, and when the chat does not come back by then it will not work', WIN, async t => {
  fakeDate(t);
  const s = setup();
  await s.step();
  t.mock.timers.tick(10_000);
  await s.answer((await s.asked()).n, 'done');
  assert.equal(await s.step(), true);
  assert.equal(s.reopen.phase(ID), 'opening');
  t.mock.timers.tick(29_000);
  assert.equal(await s.step(), true, 'counted from the answer, not from the question');
  assert.equal(s.reopen.phase(ID), 'opening');
  t.mock.timers.tick(2000);
  assert.equal(s.reopen.phase(ID), null);
  assert.equal(await s.step(), false);
  assert.deepEqual(s.there(), [false, false]);
});

test('over() removes the question and the answer, and a later step asks anew', WIN, async () => {
  const s = setup();
  await s.step();
  const { n } = await s.asked();
  await s.answer(n, 'done');
  await s.reopen.over(ID);
  assert.deepEqual([s.there(), s.reopen.phase(ID)], [[false, false], null]);
  await s.reopen.over(ID);
  assert.equal(await s.step(), true);
  assert.notEqual((await s.asked()).n, n);
});

test('nothing of an earlier run is left, and stop() leaves nothing either', WIN, async () => {
  const dataDir = throwawayFolder(), dir = join(dataDir, 'reopen');
  await mkdir(dir);
  await writeFile(join(dir, `${BESIDE}.ask`), '{}');
  const s = setup(undefined, dataDir);
  for (let i = 0; i < 100 && existsSync(dir); i++) await new Promise(done => { setTimeout(done, 10); });
  assert.equal(existsSync(dir), false);
  await s.step();
  assert.equal(existsSync(s.file('ask')), true);
  await s.reopen.stop();
  assert.deepEqual([existsSync(dir), s.reopen.phase(ID)], [false, null]);
});
