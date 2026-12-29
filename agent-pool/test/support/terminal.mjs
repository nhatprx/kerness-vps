// Claude Code open in a terminal of its own.
import { spawn } from 'node:child_process';
import { fileURLToPath } from 'node:url';
import { exited, track } from './cleanup.mjs';

const SCRIPT = fileURLToPath(new URL('terminal.py', import.meta.url));

export function openTerminal({ work, env, proxyUrl }, ...args) {
  const child = track(spawn('python3', [SCRIPT, ...args], {
    cwd: work, env: { ...env, ANTHROPIC_BASE_URL: proxyUrl }, stdio: 'ignore',
  }));
  return {
    child,
    gone: () => exited(child),
    enter: () => child.kill('SIGUSR1'),
    close: () => child.kill(),
  };
}
