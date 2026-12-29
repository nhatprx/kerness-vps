// Shared by the api-*.test.mjs files: the app over HTTP, in a throwaway folder, with made-up accounts.
import assert from 'node:assert/strict';
import { mkdirSync, readdirSync, readFileSync, symlinkSync, writeFileSync } from 'node:fs';
import { request } from 'node:http';
import { join, sep } from 'node:path';
import { pathToFileURL } from 'node:url';
import { isolatedEnv, ROOT, startApp } from './app-server.mjs';
import { stopAll, throwawayFolder } from './cleanup.mjs';
import { until } from './wait.mjs';

// Stands in for the engine's command line, so that no command (or one wrongly let through) does anything.
const STUB = `
const args = process.argv.slice(2);
process.stdout.write('stub ' + JSON.stringify(args) + '\\n');
process.stderr.write('stub-err\\n');
if (args[0] === 'server' || args.at(-1) === 'wait') {
  process.stdin.on('data', d => { process.stdout.write('got ' + d); process.exit(3); });
  process.on('message', m => { if (m.type === 'shutdown') process.exit(0); });      // how it is stopped on Windows
  setInterval(() => {}, 1000);
}
`;

// Windows links a file only for an administrator or in Developer Mode, and a junction links only a whole folder. So a
// module that passes on all of the real one stands there. A folder needs nothing: only the real modules use it.
function passOn(from, to) {
  if (from.endsWith('.js')) writeFileSync(to, `export * from ${JSON.stringify(pathToFileURL(from).href)};\n`);
}
const link = process.platform === 'win32' ? passOn : symlinkSync;

// The real engine modules, linked, with only the command line replaced.
function stubEngine(dir) {
  const engine = join(dir, 'engine'), src = join(ROOT, 'engine', 'src');
  mkdirSync(join(engine, 'src'), { recursive: true });
  for (const name of readdirSync(src)) {
    if (name !== 'index.js') link(join(src, name), join(engine, 'src', name));
  }
  writeFileSync(join(engine, 'package.json'), '{"type":"module"}');
  writeFileSync(join(engine, 'src', 'index.js'), STUB);
  return engine;
}

export const ACCOUNTS = [
  { id: 'id-a', name: 'a@example.com', type: 'oauth', hasClaudeMax: true, priority: 0 },
  { id: 'id-b', name: 'b@example.com', type: 'oauth', hasClaudePro: true, priority: 1, endsAt: '2030-01-15T00:00:00.000Z' },
  { id: 'id-c', name: 'c@example.com', type: 'oauth', provider: 'codex', priority: 2 },
  { id: 'id-d', name: 'api-1', type: 'apikey', priority: 3, routing: 'socks5h://demo:secret@proxy.example.com:1080' },
  { id: 'id-e', name: 'e@example.com', type: 'oauth', priority: 4, disabled: true },
];

// One HTTP request exactly as given (fetch does not allow a chosen Host). A dropped connection is { reset }.
function send(url, token, { method = 'GET', path, headers = {}, body }) {
  const all = { 'x-ui-token': token, ...headers };
  for (const name of Object.keys(all)) if (all[name] === undefined) delete all[name];
  if (body !== undefined) all['content-length'] = Buffer.byteLength(body);
  return new Promise((resolve, reject) => {
    const req = request(url + path, { method, headers: all, agent: false }, res => {
      let text = '';
      res.setEncoding('utf8');
      res.on('data', d => { text += d; });
      res.on('end', () => resolve({ status: res.statusCode, headers: res.headers, text }));
    });
    req.on('error', e => (['ECONNRESET', 'EPIPE'].includes(e.code) ? resolve({ reset: true }) : reject(e)));
    req.setTimeout(20_000, () => req.destroy(new Error(`no answer: ${method} ${path}`)));
    req.end(body);
  });
}

/** Status and JSON of an answer. */
export const brief = r => (r.reset ? r : { status: r.status, body: JSON.parse(r.text) });

export const keys = o => Object.keys(o).sort().join(' ');

export function assertKeys(object, names, what) {
  assert.equal(keys(object), names.split(' ').sort().join(' '), what);
}

// Nothing the app writes for "the user" may land outside the throwaway folder.
function checkThrowaway(env, dir) {
  for (const name of ['HOME', 'USERPROFILE', 'APPDATA', 'LOCALAPPDATA', 'XDG_CONFIG_HOME', 'CLAUDE_CONFIG_DIR', 'CODEX_HOME']) {
    assert(env[name]?.startsWith(dir + sep), `${name} is not in the throwaway folder`);
  }
}

// Nothing listens here, so that the app can never reach the real Telegram.
const NO_TELEGRAM = 'http://127.0.0.1:9';

/**
 * The app in a throwaway folder; `env` holds its environment, `data` its data folder.
 * Call `close` when done. `real` keeps the engine's own command line.
 */
export async function apiWorld({ demo = false, real = false, config = {}, prepare, telegram = NO_TELEGRAM } = {}) {
  const dir = throwawayFolder(), env = isolatedEnv(dir), data = join(dir, 'data');
  if (demo) env.DEMO = '1';
  // As the desktop app starts it, which keeps the computer awake: started from source, nothing does that on Windows.
  // The demo runs from source, and starts no proxy to stay awake for.
  if (process.platform === 'win32' && !demo) env.AP_DESKTOP = '1';
  if (!real) env.AP_ENGINE_DIR = stubEngine(dir);
  mkdirSync(data, { recursive: true });
  checkThrowaway(env, dir);
  prepare?.({ dir, env, data });
  const app = await startApp({ data, env, telegram, config: { proxy: { apiKey: 'tc-test-key-123456' }, accounts: ACCOUNTS, ...config } });
  const token = (await (await fetch(app.url)).text()).match(/const TOKEN = '([^']+)'/)[1];
  const raw = options => send(app.url, token, options);
  const get = async path => brief(await raw({ path }));
  const post = async (path, body, headers) => brief(await raw({
    method: 'POST', path, headers, body: typeof body === 'string' ? body : JSON.stringify(body),
  }));
  /** The events of a finished job, or of one that is about to finish. */
  const events = async id => (await raw({ path: `/api/jobs/${id}/stream` })).text
    .split('\n\n').filter(Boolean).map(line => JSON.parse(line.replace(/^data: /, '')));
  const stored = name => JSON.parse(readFileSync(join(data, name), 'utf8'));
  const close = async () => {
    await app.close();
    await stopAll();
  };
  return { ...app, dir, env, data, token, raw, get, post, events, stored, close, until };
}

const TOO_LARGE = `{"x":"${'a'.repeat(64 * 1024)}"}`;

/** A handler that reads its body: too large drops the connection, not JSON is a 500. */
export async function checkUnreadable(w, path) {
  assert.deepEqual(await w.post(path, TOO_LARGE), { reset: true }, `${path} too large`);
  for (const body of ['{', 'on=1']) {
    const r = await w.post(path, body);
    assert.equal(r.status, 500, `${path} ${body}`);
    assert.match(r.body.error, /JSON/, path);
  }
}
