// The real Claude Code program: where it is, and why a test that needs it cannot run.
import { accessSync, constants, mkdirSync, realpathSync, symlinkSync } from 'node:fs';
import { delimiter, join } from 'node:path';

function onPath(name) {
  for (const dir of (process.env.PATH || '').split(delimiter)) {
    try {
      accessSync(join(dir, name), constants.X_OK);
      return realpathSync(join(dir, name));
    } catch {
      continue;
    }
  }
  return null;
}

/** CL names the program to use; otherwise the one on PATH. */
export const CLAUDE = process.env.CL ? realpathSync(process.env.CL) : onPath('claude');

/** The `skip` option of a test: false when it can run, else the reason. */
export function needsClaude({ terminal = false } = {}) {
  // Two things stand in the way, and Developer Mode alone is not enough: putOnPath() links the program with
  // symlinkSync, and it links it as `claude`, while findClaude() on Windows looks for `claude.exe`.
  if (process.platform === 'win32') return 'on Windows this needs symlinkSync, allowed by Developer Mode, and a `claude.exe`';
  if (!CLAUDE) return 'Claude Code is not installed: put `claude` on PATH, or set CL to the program';
  if (terminal && !onPath('python3')) return 'python3 is needed to give Claude Code a terminal';
  return false;
}

/** Makes `claude` on PATH of `env` mean CLAUDE, for the app and the terminal too. */
export function putOnPath(dir, env) {
  const bin = join(dir, 'bin');
  mkdirSync(bin);
  symlinkSync(CLAUDE, join(bin, 'claude'));
  env.PATH = `${bin}${delimiter}${env.PATH}`;
}
