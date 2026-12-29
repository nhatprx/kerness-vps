// Agent Pool started from the source tree, in a throwaway folder and on ports of its own.
import { spawn } from 'node:child_process';
import { mkdirSync, writeFileSync } from 'node:fs';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { freePort, stop, track } from './cleanup.mjs';
import { until } from './wait.mjs';

export const ROOT = resolve(dirname(fileURLToPath(import.meta.url)), '..', '..');

// What the person running the tests has set must not reach the app or Claude Code: they may sit inside an agent's terminal.
const FOREIGN = /^(CLAUDE|ANTHROPIC|CODEX|AP_|UI_PORT$|TC_PORT$|ELECTRON_|(HTTPS?|ALL)_PROXY$)/i;

/** The environment of everything a test starts: its own home and agent folders under `dir`. */
export function isolatedEnv(dir) {
  const env = Object.fromEntries(Object.entries(process.env).filter(([name]) => !FOREIGN.test(name)));
  const home = join(dir, 'home');
  mkdirSync(home, { recursive: true });
  return {
    ...env, HOME: home, USERPROFILE: home, APPDATA: join(home, 'AppData'), LOCALAPPDATA: join(home, 'LocalAppData'),
    XDG_CONFIG_HOME: join(home, '.config'),
    CLAUDE_CONFIG_DIR: join(dir, 'claude'), CODEX_HOME: join(dir, 'codex'),
    AP_EDITOR_ROOTS: join(dir, 'programs'),               // never an editor of this computer
  };
}

async function client(url) {
  const page = await until('the page', () => fetch(url).then(r => r.text()).catch(() => null), 30_000);
  const token = page.match(/const TOKEN = '([^']+)'/)[1];
  return (path, body) => {
    const headers = { 'x-ui-token': token, 'content-type': 'application/json' };
    return fetch(url + path, { method: body ? 'POST' : 'GET', headers, body: body && JSON.stringify(body) });
  };
}

/** `config` is agent-pool.json without the proxy's port, which is picked here. `log` is a file for what the app says. */
export async function startApp({ data, env, config, telegram, log = 'inherit' }) {
  const ui = await freePort(), port = await freePort();
  mkdirSync(data, { recursive: true });
  writeFileSync(join(data, 'agent-pool.json'), JSON.stringify({ ...config, proxy: { ...config.proxy, port }, autoUpdate: false }));
  const child = track(spawn(process.execPath, [join(ROOT, 'src', 'server', 'server.mjs')], {
    env: { ...env, AP_DATA_DIR: data, UI_PORT: String(ui), TC_PORT: String(port), AP_TELEGRAM_API: telegram, AP_ALERT_MS: '700' },
    stdio: ['ignore', 'ignore', log, 'ipc'],
  }));
  const request = await client(`http://127.0.0.1:${ui}`);
  const api = async (path, body) => (await request(path, body)).json();
  const startProxy = async () => {
    await until('proxy', async () => (await api('/api/proxy/start', {})).ok, 30_000);
    await until('up', async () => (await api('/api/overview')).up, 30_000);
  };
  const close = () => stop(child, c => c.send({ type: 'shutdown' }));
  return { api, request, startProxy, port, proxyUrl: `http://127.0.0.1:${port}`, close, url: `http://127.0.0.1:${ui}` };
}
