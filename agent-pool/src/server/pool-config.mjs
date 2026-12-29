// The engine's config file of this pool, and the state the engine saves beside it.

import { existsSync } from 'node:fs';
import { chmod, mkdir, readFile, writeFile } from 'node:fs/promises';
import { demoAccounts } from './demo.mjs';
import { engineModule } from './engine.mjs';
import { CONFIG_PATH, DATA_DIR, DEMO, HOSTED, PROXY_PORT, RESERVED_PORTS } from './environment.mjs';
import { CannotStart } from './shutdown.mjs';

function parsed(text) {
  try { return JSON.parse(text); } catch (e) {
    // The message itself may quote the file, which holds keys.
    const at = e.message.match(/ \(line \d+ column \d+\)/)?.[0] ?? '';
    throw new CannotStart(`${CONFIG_PATH} is not valid JSON${at}. Correct it, or put a backup in its place, and start again.`);
  }
}

export async function ensureConfig() {
  await mkdir(DATA_DIR, { recursive: true, mode: 0o700 });
  if (existsSync(CONFIG_PATH)) {
    const cfg = parsed(await readFile(CONFIG_PATH, 'utf8'));
    const port = cfg?.proxy?.port;
    if (RESERVED_PORTS.has(port)) {
      throw new CannotStart(`${CONFIG_PATH} uses port ${port}, which belongs to the other teamclaude. Change proxy.port first.`);
    }
    return;
  }
  const { createDefaultConfig } = await engineModule('config.js');
  const cfg = createDefaultConfig();
  cfg.proxy.port = PROXY_PORT;
  cfg.autoUpdate = false;
  if (DEMO) cfg.accounts = demoAccounts();
  if (HOSTED) cfg.proxy.trustLoopback = false;
  await writeFile(CONFIG_PATH, JSON.stringify(cfg, null, 2) + '\n', { mode: 0o600 });
  await chmod(CONFIG_PATH, 0o600);
}

/**
 * VPS Control: every caller needs a key, as other programs run on a server too, and the proxy is where they look for it.
 * This holds the accounts, so it is only written when something differs, and by the engine, which never leaves half a file.
 * @param edit editConfig() of remote-devices.mjs
 */
export async function closeProxy(edit) {
  const proxy = (await readConfig())?.proxy;
  if (proxy?.trustLoopback === false && proxy.apiKey && !proxy.host && proxy.port === PROXY_PORT) return;
  await edit({ op: 'close', port: PROXY_PORT });
}

/** Null when it cannot be read. */
export async function readConfig() {
  try { return JSON.parse(await readFile(CONFIG_PATH, 'utf8')); } catch { return null; }
}

/** The port the proxy is set to, or undefined. */
export const configuredPort = async () => (await readConfig())?.proxy?.port;

/** The quota the engine last saved, for when it is not running. */
export async function savedQuota() {
  const statePath = CONFIG_PATH.replace(/\.json$/, '.state.json');
  try {
    const st = JSON.parse(await readFile(statePath, 'utf8'));
    return Array.isArray(st.quota) ? st.quota : [];
  } catch { return []; }
}
