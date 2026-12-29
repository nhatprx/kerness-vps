// The command that starts the engine's `run` in the user's terminal. In the desktop app the engine runs on
// the app's own binary in Node mode; on Windows the terminal is PowerShell.

import { CONFIG_PATH, ENTRY } from './environment.mjs';

const WIN = process.platform === 'win32';
const q = s => JSON.stringify(s);

export function runLine() {
  const vars = {
    TEAMCLAUDE_CONFIG: CONFIG_PATH, TEAMROUTER_CONFIG: CONFIG_PATH,
    TEAMCLAUDE_DISABLE_AUTOUPDATE: '1', TEAMROUTER_DISABLE_AUTOUPDATE: '1',
  };
  const electron = !!process.versions.electron;
  if (electron) vars.ELECTRON_RUN_AS_NODE = '1';
  const node = electron || WIN ? q(process.execPath) : 'node';
  if (WIN) return Object.entries(vars).map(([k, v]) => `$env:${k}=${q(v)}; `).join('') + `& ${node} ${q(ENTRY)} run`;
  return Object.entries(vars).map(([k, v]) => `${k}=${v === '1' ? v : q(v)} `).join('') + `${node} ${q(ENTRY)} run`;
}
