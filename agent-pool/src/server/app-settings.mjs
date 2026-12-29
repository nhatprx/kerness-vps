// app-settings.json: what the engine's config has no place for.

import { readFile, rename, writeFile } from 'node:fs/promises';
import { join } from 'node:path';
import { DATA_DIR } from './environment.mjs';

const FILE = join(DATA_DIR, 'app-settings.json');

export function createAppSettings() {
  // manual: account id -> priority from before auto order was turned on, put back when it is turned off
  let current = { autoOrder: false, manual: {}, keepAwake: false };
  return {
    get current() { return current; },
    async load() {
      try { current = { ...current, ...JSON.parse(await readFile(FILE, 'utf8')) }; } catch { /* none saved yet */ }
    },
    async save(patch) {
      const next = { ...current, ...patch };
      const tmp = FILE + '.tmp';
      await writeFile(tmp, JSON.stringify(next, null, 2) + '\n', { mode: 0o600 });
      await rename(tmp, FILE);
      current = next;
    },
  };
}
