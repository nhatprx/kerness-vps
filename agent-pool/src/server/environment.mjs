// Where things are and how this launch was asked to run, from the environment.

import { existsSync } from 'node:fs';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

export const ROOT = resolve(dirname(fileURLToPath(import.meta.url)), '..', '..');
export const ENGINE = process.env.AP_ENGINE_DIR || join(ROOT, 'engine');   // vendored teamclaude runtime
export const ENTRY = join(ENGINE, 'src', 'index.js');
// DEMO=1: a separate data dir with fake accounts and simulated live data, for trying the UI.
export const DEMO = process.env.DEMO === '1';
// AP_DATA_DIR: where config, state and backups live (the desktop app points it at the OS app-data folder).
export const DATA_DIR = process.env.AP_DATA_DIR || join(ROOT, DEMO ? 'data-demo' : 'data');
export const CONFIG_PATH = join(DATA_DIR, 'agent-pool.json');
export const UI_PORT = Number(process.env.UI_PORT) || 4747;
export const PROXY_PORT = Number(process.env.TC_PORT) || (DEMO ? 3467 : 3466);
// VPS Control: on a server the page and the way in for devices are socket files (hosted.mjs).
export const HOSTED = process.env.AP_HOSTED === '1';
export const PAGE_SOCKET = HOSTED ? process.env.AP_PAGE_SOCKET : null;
export const SHARE_SOCKET = HOSTED ? process.env.AP_SHARE_SOCKET : null;
export const RESERVED_PORTS = new Set([3456]);                    // the other teamclaude's port

/** Ends the process when it cannot run like this. */
export function checkEnvironment() {
  if (!existsSync(ENTRY)) {
    console.error(`teamclaude not found at ${ENTRY}`);
    process.exit(1);
  }
  if (HOSTED && !(PAGE_SOCKET && SHARE_SOCKET && process.env.AP_DATA_DIR)) {
    console.error('AP_HOSTED=1 needs AP_PAGE_SOCKET, AP_SHARE_SOCKET and AP_DATA_DIR.');
    process.exit(1);
  }
  if (RESERVED_PORTS.has(PROXY_PORT) || PROXY_PORT === UI_PORT) {
    console.error(`TC_PORT=${PROXY_PORT} is not allowed (3456 belongs to the other teamclaude, or it equals UI_PORT).`);
    process.exit(1);
  }
}
