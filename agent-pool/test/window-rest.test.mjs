// What is known of an editor's window before it is loaded again. The processes and the open chats are made up.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { mkdirSync, utimesSync, writeFileSync } from 'node:fs';
import { createServer } from 'node:http';
import { dirname, join } from 'node:path';
import { codexWrites } from '../src/server/chat-process.mjs';
import { listed, sessionsFolder } from '../src/server/open-sessions.mjs';
import { createWindowRest } from '../src/server/window-rest.mjs';
import { throwawayFolder } from './support/cleanup.mjs';

process.env.CODEX_HOME = throwawayFolder();        // never the user's own chats
process.env.CLAUDE_CONFIG_DIR = throwawayFolder();
process.env.AP_DATA_DIR = throwawayFolder();
const HOST = 100, LIVE = process.pid, ALSO = process.ppid, GONE = 2 ** 30;
const HOST_LINE = '/made/up/Code Helper (Plugin)';
const CLAUDE = '/home/user/.vscode/extensions/anthropic.claude-code-2.1.358/resources/native-binary/claude';
const processes = more => new Map([[HOST, { parent: 7, line: HOST_LINE }], [7, { parent: 1, line: '/made/up/Code' }], ...more]);
const chat = (pid, over = {}) => ({ pid, id: `chat-${pid}`, editor: true, began: 1000, idle: true, file: `/none/${pid}.json`, ...over });
const rest = (open, chats = { list: () => [], source: () => null }, more = {}) => (
  createWindowRest({ openChats: { listed: async () => open }, chats, ...more }));

test('only chats of the editor itself that began before count as older', async () => {
  const all = processes([[LIVE, { parent: HOST, line: CLAUDE }], [ALSO, { parent: 1, line: CLAUDE }]]);
  for (const [what, open, expected] of [
    ['before', [chat(LIVE)], [LIVE]],
    ['after', [chat(LIVE, { began: 5000 })], []],
    ['not known when', [chat(LIVE, { began: undefined })], [LIVE]],
    ['in its terminal', [chat(LIVE, { editor: false })], []],
    ['in another program', [chat(ALSO)], []],
    ['ended', [chat(GONE)], []],
    ['no list', null, []],
  ]) assert.deepEqual(await rest(open).older('/made/up/', all, 2000), expected, what);
  const open = [chat(LIVE), chat(ALSO), chat(GONE), chat(LIVE, { editor: false }), chat(LIVE, { began: 5000 })];
  assert.deepEqual(await rest(open).older('/made/up/', null, 2000), [LIVE, ALSO], 'without the processes: those of any editor');
});

test('a Claude Code in the window that is not in the list is noticed, however it is started', async () => {
  const open = [chat(LIVE)], known = [LIVE, { parent: 200, line: CLAUDE }];
  const wrapper = [200, { parent: HOST, line: `/made/up/Electron route-wrapper.mjs ${CLAUDE}` }];
  const below = [201, { parent: LIVE, line: CLAUDE }];
  assert.equal(await rest(open).unknown(HOST, processes([known, wrapper, below])), false, 'ours above it, and its own below');
  const other = ['node /x/anthropic.claude-code-1.0.0/resources/claude-code/cli.js', 'C:\\x\\claude.exe --x', '/a folder/claude'];
  for (const line of [CLAUDE, ...other]) {
    assert.equal(await rest(open).unknown(HOST, processes([known, wrapper, [300, { parent: HOST, line }]])), true, line);
    assert.equal(await rest(null).unknown(HOST, processes([[300, { parent: HOST, line }]])), true, `${line}, no list at all`);
    assert.equal(await rest(open).unknown(HOST, processes([known, wrapper, [300, { parent: 1, line }]])), false, `${line} elsewhere`);
  }
});

test('Codex is looked for each time where nobody else does, and counts as at work when that fails', async () => {
  const turns = [{ user: 'x' }], known = { agent: 'Codex', where: 'IDE', id: 'c', lastSeen: Date.now(), active: false };
  let scans = 0, list = [];
  const chats = {
    source: () => null, list: () => list, conversation: async () => ({ turns }),
    scan: async () => {
      scans += 1;
      list = [known];
    },
  };
  assert.equal((await rest([], chats).of(HOST, processes([]))).othersWork, false, 'somebody else looks');
  assert.equal((await rest([], chats, { looks: false }).of(HOST, processes([]))).othersWork, true);
  assert.equal(scans, 1);
  turns[0].answer = 'done';
  assert.equal((await rest([], chats, { looks: false }).of(HOST, processes([]))).othersWork, false);
  chats.scan = async () => { throw new Error('made up'); };
  assert.equal((await rest([], chats, { looks: false }).of(HOST, processes([]))).othersWork, true);
});

test('when a chat began is read from the file Claude Code keeps of it', async () => {
  mkdirSync(sessionsFolder(), { recursive: true });
  const about = { pid: LIVE, sessionId: 'a', startedAt: 1798129478194, entrypoint: 'claude-vscode', status: 'idle' };
  writeFileSync(join(sessionsFolder(), `${LIVE}.json`), JSON.stringify(about));
  const [open] = await listed();
  assert.deepEqual([open.began, open.editor, open.idle], [1798129478194, true, true]);
});

test('a turn of Codex goes on until its transcript says it is over, or nothing was heard of it for long', async () => {
  const now = new Date(), two = n => String(n).padStart(2, '0'), day = [now.getMonth() + 1, now.getDate()].map(two);
  const file = join(process.env.CODEX_HOME, 'sessions', String(now.getFullYear()), ...day, 'rollout-1.jsonl');
  mkdirSync(dirname(file), { recursive: true });
  const line = type => `${JSON.stringify({ type: 'event_msg', payload: { type } })}\n`;
  const after = async (minutes, ...types) => {
    writeFileSync(file, types.map(line).join(''));
    utimesSync(file, now, new Date(Date.now() - minutes * 60_000));
    return codexWrites();
  };
  assert.equal(await after(3, 'task_started', 'agent_reasoning'), true);
  assert.equal(await after(3, 'task_started', 'task_complete'), false);
  assert.equal(await after(3, 'task_started', 'turn_aborted'), false);
  assert.equal(await after(3, 'task_complete', 'task_started'), true);
  assert.equal(await after(20, 'task_started'), false);
});

test('a proxy that does not answer is not taken for one without sessions, where that matters', async t => {
  let answers = true;
  const proxy = createServer((req, res) => {
    if (!answers) return req.socket.destroy();
    res.end(JSON.stringify({ sessions: [] }));
  });
  await new Promise(done => { proxy.listen(0, '127.0.0.1', done); });
  t.after(() => { if (proxy.listening) proxy.close(); });
  const { CONFIG_PATH } = await import('../src/server/environment.mjs');
  const { poolSessions, poolSessionsForSure } = await import('../src/server/pool-sessions.mjs');
  mkdirSync(dirname(CONFIG_PATH), { recursive: true });
  writeFileSync(CONFIG_PATH, JSON.stringify({ proxy: { port: proxy.address().port, apiKey: 'made-up' }, accounts: [] }));
  assert.deepEqual([await poolSessions(), await poolSessionsForSure()], [[], []]);
  answers = false;
  assert.deepEqual(await poolSessions(), []);
  await assert.rejects(poolSessionsForSure(), /did not say/);
  await new Promise(done => { proxy.close(done); });
  assert.deepEqual(await poolSessionsForSure(), [], 'it is off: nobody works through it');
});
