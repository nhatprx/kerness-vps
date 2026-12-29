// Preloaded into an engine: everything it asks Anthropic by itself (renewals, profiles) goes to the stand-in at
// SIGN_IN_URL. While the file NO_ROOM exists, writing any file fails as on a full disk. While NO_LINE exists, what is
// asked never leaves. The sign-in in the file AFTER_SAVE is put on the first account right after a renewed one was saved.
import { existsSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import fs from 'node:fs/promises';
import { syncBuiltinESMExports } from 'node:module';
import './no-internet.mjs';

const realFetch = globalThis.fetch, realOpen = fs.open, realRename = fs.rename;
const { TEAMCLAUDE_CONFIG: CONFIG = '', NO_LINE = '', AFTER_SAVE = '' } = process.env;

globalThis.fetch = (url, options) => {
  const { hostname, pathname } = new URL(url);
  if (hostname === '127.0.0.1' || hostname === 'localhost') return realFetch(url, options);
  if (existsSync(NO_LINE)) return new Promise(() => {});
  return realFetch(process.env.SIGN_IN_URL + pathname, options);
};

fs.open = async (...args) => {
  const file = await realOpen(...args);
  if (existsSync(process.env.NO_ROOM || '')) {
    file.writeFile = () => Promise.reject(Object.assign(new Error('ENOSPC: no space left on device, write'), { code: 'ENOSPC' }));
  }
  return file;
};

fs.rename = async (from, to) => {
  await realRename(from, to);
  if (to !== CONFIG || !existsSync(AFTER_SAVE)) return;
  const config = JSON.parse(readFileSync(CONFIG, 'utf8'));
  if (!config.accounts[0].refreshToken.startsWith('refresh-renewed')) return;
  Object.assign(config.accounts[0], JSON.parse(readFileSync(AFTER_SAVE, 'utf8')));
  rmSync(AFTER_SAVE);
  writeFileSync(CONFIG, JSON.stringify(config));
};
syncBuiltinESMExports();
