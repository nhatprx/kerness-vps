// The vendored engine: its modules, and its command line as a child process that sees only this pool's config.

import { spawn } from 'node:child_process';
import { join } from 'node:path';
import { pathToFileURL } from 'node:url';
import { CONFIG_PATH, DATA_DIR, ENGINE, ENTRY, HOSTED } from './environment.mjs';
import { rulesFile } from './rules.mjs';
import { CLOSING, isEnding } from './shutdown.mjs';

// As a file:// URL: Windows refuses to import a plain path (C:\...).
export const engineModule = file => import(pathToFileURL(join(ENGINE, 'src', file)).href);

/** The functions of the engine that the page's data needs. */
export async function loadEngine() {
  const { providerOf } = await engineModule('provider.js');
  const { recentModelLabels } = await engineModule('dashboard.js');
  const { distributionMode, resolveExpiryRouting } = await engineModule('account-manager.js').catch(() => ({}));
  return { providerOf, recentModelLabels, distributionMode, resolveExpiryRouting };
}

/** What a function of the engine returns, or `other` when it is missing or fails. */
export function attempt(fn, other) {
  try { return fn(); } catch { return other; }
}

/** For every engine process, so none is started once the app is closing. */
export function childEnv() {
  if (isEnding()) throw new Error(CLOSING);
  const env = {};
  for (const [k, v] of Object.entries(process.env)) {
    if (/^(TEAMCLAUDE_|TEAMROUTER_)/.test(k) || k === 'TC_ACCT') continue;
    env[k] = v;
  }
  env.TEAMCLAUDE_CONFIG = CONFIG_PATH;
  env.TEAMROUTER_CONFIG = CONFIG_PATH;
  env.AGENT_POOL_RULES = rulesFile(DATA_DIR);
  env.AGENT_POOL_CLAUDE_FINDER = new URL('claude-program.mjs', import.meta.url).href;
  env.TEAMCLAUDE_DISABLE_AUTOUPDATE = '1';
  env.TEAMROUTER_DISABLE_AUTOUPDATE = '1';
  // VPS Control: the browser is on another computer, so sign-ins end with something to paste on the page.
  // Other users are there too, and a command must not send one of them the key of the pool.
  if (HOSTED) {
    Object.assign(env, { TEAMCLAUDE_PASTE: '1', TEAMCLAUDE_REMOTE: '1', AGENT_POOL_OWN_PORT: new URL('own-port.mjs', import.meta.url).href });
  }
  env.NO_COLOR = '1';
  env.FORCE_COLOR = '0';
  return env;
}

/** Starts an engine command. @param stdin 'pipe' or 'ignore' @param more 'ipc' for one that is asked to end over IPC */
export function spawnEngine(args, stdin, ...more) {
  return spawn(process.execPath, [ENTRY, ...args], { cwd: DATA_DIR, env: childEnv(), stdio: [stdin, 'pipe', 'pipe', ...more] });
}
