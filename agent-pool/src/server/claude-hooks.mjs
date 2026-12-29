// Our hooks in the settings of Claude Code: adding them to ~/.claude/settings.json (a copy is kept first), and taking them
// out again, with nothing else changed. open-chats.mjs has two more.

import { readFile, writeFile, rename, mkdir, realpath, stat } from 'node:fs/promises';
import { homedir } from 'node:os';
import { join } from 'node:path';

export const HOOK_PATH = '/hooks/agent-pool-claude';
const HOLD_S = 3600;
const settingsPath = () => join(process.env.CLAUDE_CONFIG_DIR || join(homedir(), '.claude'), 'settings.json');
const ours = h => (typeof h?.url === 'string' && h.url.includes(HOOK_PATH)) || (Array.isArray(h?.args) && h.args.some(a => /telegram-open\.(sh|ps1)$/.test(a)));

export const hookEntry = (port, secret) => ({ hooks: [{ type: 'http', url: `http://127.0.0.1:${port}${HOOK_PATH}`, timeout: HOLD_S, headers: { Authorization: `Bearer ${secret}` } }] });

/** Adds, replaces or removes (null) our hooks: { event: entry|null }. The file is copied to backupDir first, if given. */
export async function setHooks(entries, backupDir) {
  let path = settingsPath(), before = null;
  try {
    path = await realpath(path);
    before = await readFile(path, 'utf8');
  } catch (e) { if (e.code !== 'ENOENT') throw e; }
  if (before == null && !Object.values(entries).some(Boolean)) return;
  let cfg;
  try { cfg = before?.trim() ? JSON.parse(before.replace(/^\uFEFF/, '')) : {}; } catch {
    throw new Error(`${path} is not valid JSON, so it was left alone. Fix it and try again.`);
  }
  const was = JSON.stringify(cfg);
  for (const [event, entry] of Object.entries(entries)) {
    const rest = (cfg.hooks?.[event] || []).map(g => ({ ...g, hooks: (g.hooks || []).filter(h => !ours(h)) })).filter(g => g.hooks.length);
    if (entry) rest.push(entry);
    if (rest.length) cfg.hooks = { ...cfg.hooks, [event]: rest };
    else if (cfg.hooks) {
      delete cfg.hooks[event];
      if (!Object.keys(cfg.hooks).length) delete cfg.hooks;
    }
  }
  if (JSON.stringify(cfg) === was) return;
  if (before != null && backupDir) {
    await mkdir(backupDir, { recursive: true, mode: 0o700 });
    await writeFile(join(backupDir, `settings-${new Date().toISOString().replace(/[:.]/g, '-')}.json`), before, { mode: 0o600 });
  } else if (before == null) await mkdir(join(path, '..'), { recursive: true });
  const mode = before == null ? 0o600 : (await stat(path)).mode & 0o777, tmp = `${path}.agent-pool.tmp`;
  await writeFile(tmp, JSON.stringify(cfg, null, 2) + '\n', { mode });
  await rename(tmp, path);
}
