// Which engine commands the page may run. Those that write outside this pool's folder are refused.

import { HOSTED } from './environment.mjs';

const ALLOWED = new Set([
  'login', 'import', 'accounts', 'status', 'env', 'alias', 'codex-config', 'switch',
  'remove', 'disable', 'enable', 'cordon', 'uncordon', 'release', 'priority', 'ends',
  'rename', 'route', 'routes', 'routing', 'threshold', 'distribute', 'expiry', 'probe',
  'warmup', 'api', 'encryption', 'local', 'service', 'version', 'help',
]);
const REFUSED = {
  server: 'Use the power button in the header.',
  run: 'Needs a real terminal. Copy the command from Settings → Connect.',
  attach: 'Needs a real terminal.',
  dashboard: 'The browser dashboard is turned off; this app shows the same information.',
  update: 'Updating the global install would affect another teamclaude on this computer.',
  callback: 'Syncing tokens between installs could clash with the running proxy.',
  statusline: 'Only used inside Claude Code.',
  'stop-hook': 'Only used inside Claude Code.',
};

/** Null when the page may run this, or why not. */
export function checkArgs(args) {
  if (!Array.isArray(args) || args.length === 0 || args.length > 40) return 'Empty or too long command.';
  for (const a of args) {
    if (typeof a !== 'string' || a.length > 4000 || a.includes('\0')) return 'Invalid argument.';
  }
  const [cmd, ...rest] = args;
  if (HOSTED && cmd === 'import') return '"import" is blocked: It takes the sign-in of this computer, and nobody is signed in on a server.';      // VPS Control
  if (REFUSED[cmd]) return `"${cmd}" is blocked: ${REFUSED[cmd]}`;
  if (!ALLOWED.has(cmd)) return `Command not allowed: ${cmd}`;
  if ((cmd === 'alias' || cmd === 'codex-config') && rest.some(a => a === '--install' || a === '--uninstall')) {
    return `${cmd} --install/--uninstall writes outside agent-pool (shell rc / ~/.codex). Only printing is allowed.`;
  }
  if (cmd === 'service' && !['status', 'print'].includes(rest[0])) {
    return 'service install/uninstall would replace the service of another teamclaude on this computer. '
      + 'Only status/print are allowed.';
  }
  return null;
}
