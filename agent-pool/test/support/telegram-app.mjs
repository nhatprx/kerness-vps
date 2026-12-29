// The whole app with a fake proxy and a fake Claude Code, linked to a fake Bot API.
import { chmodSync, copyFileSync, existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { createServer } from 'node:http';
import { delimiter, dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { putStandIn } from './stand-in.mjs';
import { folder, freePort, listen, ROOT, SESSION, start, TOKEN, until } from './telegram-rig.mjs';

const HERE = dirname(fileURLToPath(import.meta.url));
const WIN = process.platform === 'win32';
const FOREIGN = /^(CLAUDE|ANTHROPIC|CODEX|AP_|UI_PORT$|TC_PORT$|ELECTRON_|(HTTPS?|ALL)_PROXY$)/i;

function transcript(file, work) {
  const put = o => writeFileSync(file, `${JSON.stringify({ timestamp: new Date().toISOString(), cwd: work, ...o })}\n`, { flag: 'a' });
  const now = d => new Date(Date.now() + d).toISOString();
  return {
    file,
    /** The end of a turn. `from` is what started the program: sdk-cli for `claude -p`, claude-vscode for an editor. */
    answer: (text, from, d = 0) => put({
      type: 'assistant', entrypoint: from, timestamp: now(d), message: { stop_reason: 'end_turn', content: [{ type: 'text', text }] },
    }),
    user: (content, from) => put({ type: 'user', entrypoint: from, message: { role: 'user', content } }),
  };
}

/** Looking whether the chat is open somewhere takes a while, and finds that it is not. */
function slowLook(at) {
  writeFileSync(at('bin/ps'), '#!/bin/sh\nsleep 0.7\n');
  chmodSync(at('bin/ps'), 0o755);
  writeFileSync(at('data/telegram-open.json'), JSON.stringify([[SESSION, process.pid]]));
}

/** What Claude Code asks its user, as its hook sends it. Resolves with the answer, '' when it is left to the computer. */
async function askHook(at, command) {
  const { port, secret } = JSON.parse(readFileSync(at('data/telegram-hook.json'), 'utf8'));
  const res = await fetch(`http://127.0.0.1:${port}/hooks/agent-pool-claude`, {
    method: 'POST', headers: { authorization: `Bearer ${secret}` },
    body: JSON.stringify({ session_id: SESSION, tool_name: 'Bash', tool_input: { command, description: command } }),
  });
  return res.text();
}

/** The whole app with one chat, already linked and allowed to write to agents. `log` is an open file for what it says. */
export async function app(tg, { from = 'sdk-cli', slow = false, settings, log = 'inherit' } = {}) {
  const dir = folder(), at = name => join(dir, name), work = at('work');
  for (const d of ['data', 'work', 'home', 'bin', 'claude/projects/p']) mkdirSync(at(d), { recursive: true });
  if (WIN) {
    putStandIn(at('bin/claude.exe'), join(HERE, 'fake-claude.mjs'));
  } else {
    copyFileSync(join(HERE, 'fake-claude.mjs'), at('bin/claude'));
    chmodSync(at('bin/claude'), 0o755);
  }
  if (slow) slowLook(at);
  if (settings) writeFileSync(at('claude/settings.json'), settings);
  const talk = transcript(at(`claude/projects/p/${SESSION}.jsonl`), work);
  talk.answer('from before', from, -60_000);
  const pool = { knows: true };         // whether the proxy still knows the chat
  const port = await listen(createServer((_, res) => {
    res.end(JSON.stringify({ sessions: pool.knows ? [{ session: SESSION, active: true, lastSeen: Date.now() }] : [] }));
  }));
  const ui = await freePort();
  writeFileSync(at('data/agent-pool.json'), JSON.stringify({ proxy: { port, apiKey: 'tc-test' }, autoUpdate: false, accounts: [] }));
  const env = {
    ...Object.fromEntries(Object.entries(process.env).filter(([k]) => !FOREIGN.test(k))),
    HOME: at('home'), USERPROFILE: at('home'), APPDATA: at('appdata'), LOCALAPPDATA: at('local'),
    CLAUDE_CONFIG_DIR: at('claude'), CODEX_HOME: at('codex'), AP_DATA_DIR: at('data'),
    AP_EDITOR_ROOTS: at('programs'),
    PATH: `${at('bin')}${delimiter}${process.env.PATH}`, UI_PORT: String(ui), TC_PORT: String(await freePort()),
    AP_HOOK_RETRY_MS: process.env.AP_HOOK_RETRY_MS || '', AP_TELEGRAM_API: tg.url, FAKE_LOG: at('runs.log'), FAKE_TRANSCRIPT: talk.file,
  };
  const stdio = ['ignore', 'ignore', log, ...(WIN ? ['ipc'] : [])];
  const boot = () => start(process.execPath, [join(ROOT, 'src', 'server', 'server.mjs')], { env, stdio });
  let server = boot();
  const url = `http://127.0.0.1:${ui}`;
  // New at each start of the app.
  const readToken = async () => {
    const page = await until('the app', () => fetch(url).then(r => r.text()).catch(() => null), 30_000);
    return page.match(/const TOKEN = '([^']+)'/)[1];
  };
  let token = await readToken();
  const api = async (path, data) => (await fetch(url + path, {
    method: data ? 'POST' : 'GET',
    headers: { 'x-ui-token': token ??= await readToken(), 'content-type': 'application/json' },
    body: data && JSON.stringify(data),
  })).json();
  const { link } = await api('/api/telegram/connect', { token: TOKEN });
  tg.say(`/start ${link.split('=')[1]}`);
  // Windows first tries out the program for editors, for which the app gives it 20 s: antivirus looks at a new program.
  await tg.wait(/Linked/, WIN ? 30_000 : undefined);
  await until('the chat', async () => (await api('/api/telegram')).chats.length);
  tg.say('/chats');
  const list = await tg.wait(/Tap a chat/);
  tg.press(tg.button(list, /./));
  await tg.wait(/You are in/);
  const runs = () => {
    try {
      return readFileSync(at('runs.log'), 'utf8').split('\n').filter(Boolean).map(l => JSON.parse(l));
    } catch {
      return [];      // nothing ran yet
    }
  };
  const ask = command => askHook(at, command);
  /** Until the app knows a tab that was opened, and has let its program start Claude Code. */
  const tabKnown = () => until('the app knows the tab', () => existsSync(at('runs.log.tabs')), 20_000);
  /** Quits the app as the desktop app does, and starts it again. `closed` is called in between. */
  async function restart(closed) {
    const gone = new Promise(done => { server.once('exit', done); });
    if (WIN) server.send({ type: 'shutdown' });      // a signal there ends it on the spot
    else server.kill('SIGTERM');
    await gone;
    await closed?.();
    server = boot();
    token = null;
  }
  return {
    at, api, pool, talk, runs, ask, restart, tabKnown, open: () => open(at, env), editor: () => editor(at, env),
    mute: () => api('/api/telegram/follow', { id: SESSION, on: false }),
  };
}

/** The program the app writes for editors, as one starts it to open the chat. */
const open = (at, env) => start(at(`data/claude-in-editor.${WIN ? 'exe' : 'sh'}`), [
  ...(WIN ? [process.execPath, join(HERE, 'fake-claude.mjs')] : [at('bin/claude')]),
  '--output-format', 'stream-json', '--input-format', 'stream-json', '--resume', SESSION,
], { env, stdio: ['pipe', 'pipe', 'inherit'], windowsHide: true });

/** The chat opened in an editor. */
async function editor(at, env) {
  const child = open(at, env);
  let out = '';
  child.stdout.on('data', d => { out += d; });
  const write = o => child.stdin.write(`${JSON.stringify(o)}\n`);
  write({ type: 'control_request', request_id: 'init', request: { subtype: 'initialize' } });
  await until('the editor', () => out.includes('control_response'));
  return { child, type: content => write({ type: 'user', message: { role: 'user', content } }) };
}
