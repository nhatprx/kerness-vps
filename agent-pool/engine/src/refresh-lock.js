// Agent Pool: one renewal at a time of an account's sign-in, among the processes of this computer that share the
// config file (two proxies during a hand-over, or the proxy and a command).
//
// A renewal uses up the refresh token it sends. Two processes sending the same one, or a new token that never
// reaches the disk, cost the account its sign-in. So a renewal happens under a lock file beside the config, looks at
// the disk first (somebody else may have renewed, or the person signed in again) and is saved before the lock goes.
//
// The lock must not become a fault of its own:
// - It is broken at once when its process is gone. Otherwise when it has shown no sign of life for STALE_MS: the
//   holder touches the file every BEAT_MS. That is counted in time this process spent looking, never by comparing
//   clocks, so neither a moved clock nor a sleep breaks a live lock, and a reused process id cannot keep a dead one.
// - It is named after the refresh token, as that is what may be sent only once: two rows with one sign-in share a lock,
//   and the new tokens are written to both. One left by a killed process is removed at the next renewal of any account.
// - It holds room on the disk. No room, or a folder that cannot be written, means a new token could not be saved:
//   then the old one is not used up. The account works on until its token expires, and again as soon as there is room.
import { createHash, randomBytes, randomUUID } from 'node:crypto';
import { readFileSync, unlinkSync } from 'node:fs';
import { lstat, open, readdir, readFile, realpath, stat, truncate, utimes } from 'node:fs/promises';
import { basename, dirname, join } from 'node:path';
import { envVar } from './brand.js';
import { atomicConfigUpdate, getConfigPath, loadConfig } from './config.js';
import { isRefreshRejection, isTokenExpired, normalizeExpiresAt } from './oauth.js';
import { setRefreshTokenExpiry } from './refresh-token-expiry.js';

/** @typedef {{ accessToken: string, refreshToken: string, expiresAt: number, refreshTokenExpiresAt?: number }} Tokens */

const POLL_MS = 100;
const BEAT_MS = 2_000;
const STALE_MS = Number(envVar('REFRESH_LOCK_STALE_MS')) || 30_000;
const LONGEST_LOOK_MS = 1_000;       // the most one look adds to the silence of a holder
const RENEWAL_BUDGET_MS = 45_000;    // so that who waits for it is served within LONGEST_WAIT_MS
const LONGEST_WAIT_MS = 60_000;
const WRITE_TRIES = 3;               // Windows refuses a name for a moment after the file was deleted
const MIN_ROOM = 64 * 1024;
const MAX_SPENT = 1_000;
const WARN_EVERY_MS = 60_000;

const mine = new Set();              // ids of the locks this process holds
const watched = new Map();           // lock path -> { sign, silent, at }: a holder's last sign of life
const spent = new Set();             // digests of refresh tokens this process has used up
let warnedAt = -Infinity;

const digest = (/** @type {string} */ text) => createHash('sha256').update(text).digest('hex').slice(0, 24);
const sleep = (/** @type {number} */ ms) => new Promise(resolve => setTimeout(resolve, ms));

/** @param {string} text a lock file: one line of JSON, then filling
 * @returns {{ pid?: number, id?: string }} */
function ownerOf(text) {
  try { return JSON.parse(text.slice(0, text.indexOf('\n'))) || {}; } catch { return {}; }
}

/** The new lock's id, or null when there is a lock already. Throws when the folder takes no file of that size. */
async function create(/** @type {string} */ path, /** @type {number} */ room) {
  let file;
  try { file = await open(path, 'wx', 0o600); } catch (/** @type {any} */ err) {
    if (err.code === 'EEXIST') return null;
    throw err;
  }
  const id = randomUUID();
  mine.add(id);
  try {
    // Random, so that a file system that compresses still sets the room aside.
    await file.writeFile(Buffer.concat([Buffer.from(`${JSON.stringify({ pid: process.pid, id })}\n`), randomBytes(room)]));
    await file.sync();
    return id;
  } catch (err) {
    mine.delete(id);
    try { unlinkSync(path); } catch { /* found and broken by the next one, like any lock without an owner */ }
    throw err;
  } finally { await file.close().catch(() => {}); }
}

/** Whether the lock at `path` is still the one with `id` (undefined: one that names no owner). */
function holds(/** @type {string} */ path, /** @type {string|undefined} */ id) {
  try { return ownerOf(readFileSync(path, 'utf8')).id === id; } catch { return false; }
}

function processGone(/** @type {{ pid?: number, id?: string }} */ owner) {
  if (!Number.isInteger(owner.pid) || Number(owner.pid) <= 0) return false;
  if (owner.pid === process.pid) return !mine.has(owner.id);
  try { process.kill(Number(owner.pid), 0); return false; } catch (/** @type {any} */ err) { return err.code === 'ESRCH'; }
}

function silentTooLong(/** @type {string} */ path, /** @type {string} */ sign) {
  const now = performance.now(), last = watched.get(path);
  if (last?.sign !== sign) {
    watched.set(path, { sign, silent: 0, at: now });
    return false;
  }
  last.silent += Math.min(now - last.at, LONGEST_LOOK_MS);
  last.at = now;
  return last.silent >= STALE_MS;
}

/** 'free' when the next try may succeed, 'held', or 'stuck': dead, but it cannot be removed. */
async function lookAt(/** @type {string} */ path) {
  let at;
  try { at = (await lstat(path)).mtimeMs; } catch (/** @type {any} */ err) { return err.code === 'ENOENT' ? 'free' : 'held'; }
  const owner = ownerOf(await readFile(path, 'utf8').catch(() => ''));
  if (!processGone(owner) && !silentTooLong(path, `${owner.id} ${at}`)) return 'held';
  watched.delete(path);
  try {
    // Only the one judged dead: another process may have broken it already and hold a new one.
    if (ownerOf(readFileSync(path, 'utf8')).id === owner.id) unlinkSync(path);
    return 'free';
  } catch (/** @type {any} */ err) { return err.code === 'ENOENT' ? 'free' : 'stuck'; }
}

/** The lock's id; 'held' when it is still somebody else's, at once without `wait`; 'stuck' as in lookAt. */
async function take(/** @type {string} */ path, /** @type {number} */ room, /** @type {boolean} */ wait) {
  const end = performance.now() + (wait ? LONGEST_WAIT_MS : 0);
  for (let failed = 0, freed = 0; ;) {
    try {
      const id = await create(path, room);
      if (id) return id;
    } catch (err) {
      if (!wait || ++failed >= WRITE_TRIES) throw err;
      await sleep(POLL_MS);
      continue;
    }
    const state = await lookAt(path);
    if (state === 'stuck') return state;
    if (state === 'free' && ++freed < 10) continue;
    if (performance.now() >= end) return 'held';
    await sleep(POLL_MS);
  }
}

/** The account's row in the config, by entry id only (see findConfigAccount in index.js). */
const rowIn = (/** @type {any} */ config, /** @type {Record<string, any>} */ account) =>
  (account.id && config?.accounts.find((/** @type {any} */ a) => a?.id === account.id)) || null;
const rowOnDisk = async (/** @type {Record<string, any>} */ account) => rowIn(await loadConfig({ applyProxy: false }), account);
const tokensOf = (/** @type {Record<string, any>} */ row) => setRefreshTokenExpiry(
  /** @type {Tokens} */ ({ accessToken: row.accessToken, refreshToken: row.refreshToken, expiresAt: row.expiresAt }), row.refreshTokenExpiresAt);
/** A row with a sign-in that this process has not itself used up. */
const usable = (/** @type {any} */ row) => !!(row?.accessToken && row.refreshToken && !row.longLived && !spent.has(digest(row.refreshToken)));

function renewedElsewhere(/** @type {any} */ row, /** @type {Record<string, any>} */ account) {
  if (!usable(row)) return false;
  // Whoever replaced the refresh token on the disk had the last word, whatever end the new access token has. Not so when
  // the account reads its sign-in from a file (importFrom): that one may be newer than the row, and only the ends tell.
  if (row.refreshToken !== account.refreshToken && !row.importFrom) return true;
  if (row.accessToken === account.credential) return false;
  return (normalizeExpiresAt(row.expiresAt) ?? 0) > (normalizeExpiresAt(account.expiresAt) ?? 0);
}

/**
 * Whether `row` may get tokens that replace the refresh token `replaced`: it still holds that one, or one that is used
 * up. Else it holds them already, or a newer sign-in.
 * @param {any} row @param {string|null|undefined} replaced
 */
export const replaceable = (row, replaced) => (row.refreshToken || null) === (replaced || null) || spent.has(digest(row.refreshToken || ''));

function put(/** @type {any} */ row, /** @type {Tokens} */ tokens) {
  Object.assign(row, { accessToken: tokens.accessToken, refreshToken: tokens.refreshToken, expiresAt: tokens.expiresAt });
  setRefreshTokenExpiry(row, tokens.refreshTokenExpiresAt);
}

/** Writes the new tokens, also to other rows with the same sign-in. A sign-in that reached the disk during the renewal stays, and is what this resolves to. */
async function save(/** @type {Record<string, any>} */ account, /** @type {any} */ before, /** @type {Tokens} */ tokens) {
  /** @type {Tokens|null} */
  let result = tokens;
  try {
    await atomicConfigUpdate((/** @type {any} */ config) => {
      const row = rowIn(config, account);
      for (const other of config.accounts) if (other !== row && other?.refreshToken === account.refreshToken) put(other, tokens);
      if (!row) return;
      if (before && (row.refreshToken !== before.refreshToken || row.accessToken !== before.accessToken)) {
        result = usable(row) ? tokensOf(row) : null;
        return;
      }
      put(row, tokens);
    });
  } catch (/** @type {any} */ err) {
    console.error(`[TeamClaude] The renewed token is in use but not saved yet (${reasonOf(err)})`);
  }
  return result;
}

/** The renewal itself, under the lock at `path`. `before`: the account's row as it was read under that lock.
 * @param {Record<string, any>} account @param {any} renew @param {any} before @param {string} path */
async function renewHeld(account, renew, before, path) {
  const sent = account.refreshToken;
  let tokens;
  try { tokens = await renew({ budgetMs: RENEWAL_BUDGET_MS }); } catch (err) {
    // Refused: used up by somebody who did not take the lock, or replaced meanwhile. What the disk holds then counts.
    const row = isRefreshRejection(err) ? await rowOnDisk(account).catch(() => null) : null;
    if (usable(row) && row.refreshToken !== sent) return tokensOf(row);
    throw err;
  }
  if (tokens.refreshToken !== sent) spent.add(digest(sent));
  if (spent.size > MAX_SPENT) spent.delete(spent.values().next().value);
  await truncate(path, 128).catch(() => {});      // the room is for the config that is written now
  return save(account, before, tokens);
}

/** For a log or an answer: a parse error's own message can quote the config. */
const reasonOf = (/** @type {any} */ err) => err.code || err.name;

/** Not renewed, because the new token could not be saved: null while the token works, else a passing error. */
function notSavable(/** @type {any} */ err, /** @type {boolean} */ needed) {
  const why = `agent-pool.json cannot be read and saved (${reasonOf(err)}). Check for free disk space and write access to its folder`;
  if (needed) throw Object.assign(new Error(why), { code: 'RENEWAL_NOT_SAVABLE' });
  if (performance.now() - warnedAt > WARN_EVERY_MS) {
    warnedAt = performance.now();
    console.error(`[TeamClaude] Tokens are not renewed, and accounts stop when theirs expires: ${why}`);
  }
  return null;
}

/**
 * Renews an account's token, or takes the one another process renewed. Null: keep the current token, it still works
 * and somebody else is renewing it.
 * @param {Record<string, any>} account  its entry id, credential, refreshToken and expiresAt; a copy, not changed meanwhile
 * @param {(opts: { budgetMs: number }) => Promise<Tokens>} renew
 * @param {boolean} force  the token was just rejected, so keeping it is no option
 * @returns {Promise<Tokens|null>}
 */
export async function renewOnce(account, renew, force) {
  const needed = force || isTokenExpired(account.expiresAt);
  const config = await realpath(getConfigPath()).catch(() => getConfigPath());
  const path = `${config}.${digest(account.refreshToken)}.refresh`;
  await sweep(config, path);
  for (;;) {
    let id, before;
    try {
      id = await take(path, Math.max(MIN_ROOM, 2 * (await stat(config)).size), needed);
      if (id !== 'held') before = await rowOnDisk(account);
    } catch (err) {
      release(path, id);
      return notSavable(err, needed);
    }
    if (id === 'held') {
      if (!needed) return null;
      throw Object.assign(new Error('another process on this computer is still renewing it'), { code: 'RENEWAL_BUSY' });
    }
    const beat = setInterval(() => { utimes(path, new Date(), new Date()).catch(() => {}); }, BEAT_MS);
    try {
      if (renewedElsewhere(before, account)) return tokensOf(before);
      if (before?.longLived) return null;
      if (id !== 'stuck' && !holds(path, id)) continue;      // broken by a process that judged the lock before this one
      return await renewHeld(account, renew, before, path);
    } finally {
      clearInterval(beat);
      release(path, id);
    }
  }
}

/** Removes the locks of processes that are gone: their sign-in may have changed, so nobody would look for them again. */
async function sweep(/** @type {string} */ config, /** @type {string} */ own) {
  const names = await readdir(dirname(config)).catch(() => []);
  for (const name of names) {
    const path = join(dirname(config), name);
    if (name.startsWith(`${basename(config)}.`) && name.endsWith('.refresh') && path !== own) await lookAt(path);
  }
}

function release(/** @type {string} */ path, /** @type {string|undefined} */ id) {
  if (!id || !mine.delete(id)) return;
  try { if (holds(path, id)) unlinkSync(path); } catch { /* its owner is known not to hold it any more */ }
}
