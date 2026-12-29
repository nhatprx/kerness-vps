// A made-up home for the test that is running: HOME and the Windows and Linux equivalents all point into a
// throwaway folder, so the real settings of any editor are out of reach. Fails rather than go on without that.
import assert from 'node:assert/strict';
import { mkdirSync } from 'node:fs';
import { homedir } from 'node:os';
import { delimiter, join } from 'node:path';
import { throwawayFolder } from './cleanup.mjs';

const SYSTEM_PATH = ['/usr/bin', '/bin'];

/**
 * PATH becomes the home's own `bin` plus the system's tools, and editors are looked for in `programs` alone: no editor or
 * cloudflared of this computer is found.
 */
export function ownHome() {
  const home = throwawayFolder(), bin = join(home, 'bin'), programs = join(home, 'Programs');
  mkdirSync(bin);
  mkdirSync(programs);
  Object.assign(process.env, {
    HOME: home, USERPROFILE: home, APPDATA: join(home, 'AppData'), LOCALAPPDATA: join(home, 'LocalAppData'),
    XDG_CONFIG_HOME: join(home, '.config'),
    AP_EDITOR_ROOTS: programs, PATH: [bin, ...SYSTEM_PATH].join(delimiter),
  });
  assert.equal(homedir(), home, 'the home of this process is the made-up one');
  return { home, bin, programs };
}
