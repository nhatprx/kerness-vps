// The lock around a renewal, when the lock itself is the trouble: left behind, unreadable, in the way, or of a holder
// whose process id now belongs to somebody else. It must cost no sign-in and stop no account for long.
import { after, beforeEach, test } from 'node:test';
import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { createHash } from 'node:crypto';
import { existsSync, mkdirSync, readdirSync, readFileSync, rmSync, statSync, utimesSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { stopAll, throwawayFolder, track } from './support/cleanup.mjs';
import { sleep, until } from './support/wait.mjs';
import './support/no-internet.mjs';

const STALE_MS = 1500;
const dir = throwawayFolder(), config = join(dir, 'agent-pool.json');
Object.assign(process.env, { TEAMCLAUDE_CONFIG: config, TEAMCLAUDE_REFRESH_LOCK_STALE_MS: String(STALE_MS) });
const { renewOnce } = await import('../engine/src/refresh-lock.js');
const HOUR = 3_600_000;
const tokens = (name, hours = 8) => (
  { accessToken: `access-${name}`, refreshToken: `refresh-${name}`, expiresAt: Date.now() + hours * HOUR });
const row = () => JSON.parse(readFileSync(config, 'utf8')).accounts[0];
const save = sign => writeFileSync(config, JSON.stringify({ proxy: {}, accounts: [{ id: 'a', name: 'A', type: 'oauth', ...sign }] }));
const account = sign => ({ id: 'a', name: 'A', credential: sign.accessToken, refreshToken: sign.refreshToken, expiresAt: sign.expiresAt });
const lockFiles = () => readdirSync(dir).filter(name => name.endsWith('.refresh'));
const refuse = () => Promise.reject(Object.assign(new Error('refused'), { status: 400, grantRefused: true }));
let lock, old;

after(stopAll);
/** The disk holds `sign`, and `lock` is the lock of its renewal. */
function begin(sign) {
  old = sign;
  save(old);
  lock = `${config}.${createHash('sha256').update(old.refreshToken).digest('hex').slice(0, 24)}.refresh`;
}
beforeEach(() => {
  for (const name of readdirSync(dir)) rmSync(join(dir, name), { recursive: true });
  begin(tokens(`old-${Math.random()}`, -1));
});

const leave = owner => writeFileSync(lock, owner === null ? '' : `${JSON.stringify(owner)}\nfilling`);
async function renewed(sign = old) {
  const start = performance.now();
  let calls = 0;
  const next = tokens('new');
  const renew = async () => {
    calls++;
    return next;
  };
  const got = await renewOnce(account(sign), renew, true);
  assert.deepEqual([got.refreshToken, calls, row().refreshToken], [next.refreshToken, 1, next.refreshToken]);
  assert.deepEqual(lockFiles(), []);
  return performance.now() - start;
}

test('a lock of a process that is gone is broken at once', async () => {
  const child = track(spawn(process.execPath, ['-e', '']));
  await new Promise(resolve => child.on('exit', resolve));
  leave({ pid: child.pid, id: 'x' });
  assert(await renewed() < 1000);
});

test('a lock with this process id, from before a restart, is broken at once', async () => {
  leave({ pid: process.pid, id: 'x' });
  assert(await renewed() < 1000);
});

for (const [what, owner] of [['whose process id somebody else has now', { pid: process.ppid, id: 'x' }], ['without an owner', null]]) {
  test(`a lock ${what} is broken after the time without a sign of life`, async () => {
    leave(owner);
    const took = await renewed();
    assert(took > STALE_MS * 0.9 && took < STALE_MS * 4, `took ${took} ms`);
  });
}

test('the clock says nothing about a lock: one dated tomorrow, and one dated a year ago, wait the same', async () => {
  for (const days of [1, -365]) {
    begin(tokens(`clock-${days}`, -1));
    leave({ pid: process.ppid, id: 'x' });
    const date = new Date(Date.now() + days * 24 * HOUR);
    utimesSync(lock, date, date);
    const took = await renewed();
    assert(took > STALE_MS * 0.9 && took < STALE_MS * 4, `${days} days: took ${took} ms`);
  }
});

test('a holder that shows signs of life keeps its lock, and what it saves is taken', async () => {
  leave({ pid: process.ppid, id: 'x' });
  const beat = setInterval(() => utimesSync(lock, new Date(), new Date()), 300);
  const next = tokens('theirs');
  const done = sleep(STALE_MS * 2).then(() => {
    clearInterval(beat);
    save(next);
    rmSync(lock);
  });
  const got = await renewOnce(account(old), () => assert.fail('renewed a token somebody else was renewing'), true);
  assert.equal(got.refreshToken, next.refreshToken);
  await done;
});

test('while somebody else renews, a token that still works is kept without a wait, and a dead lock ends all the same', async () => {
  begin(tokens('works', 0.05));
  leave({ pid: process.ppid, id: 'x' });
  let calls = 0;
  const renew = async () => {
    calls++;
    return tokens('later');
  };
  const start = performance.now();
  assert.equal(await renewOnce(account(old), renew, false), null);
  assert(performance.now() - start < 500);
  const got = await until('the dead lock is broken by looking alone', () => renewOnce(account(old), renew, false), STALE_MS * 5);
  assert.deepEqual([got.refreshToken, calls], ['refresh-later', 1]);
});

test('something in the way that cannot be removed does not stop the renewal', async () => {
  mkdirSync(lock);
  const next = tokens('new');
  assert.equal((await renewOnce(account(old), async () => next, true)).refreshToken, next.refreshToken);
  assert.equal(row().refreshToken, next.refreshToken);
});

test('an old sign-in on disk, already used up by this process, is not taken for a new one', async () => {
  await renewed();
  const held = account(row());
  save({ ...old, expiresAt: Date.now() + 99 * HOUR });      // as when the new one could not be saved
  const next = tokens('third');
  let sent;
  const got = await renewOnce(held, async () => {
    sent = held.refreshToken;
    return next;
  }, true);
  assert.deepEqual([sent, got.refreshToken, row().refreshToken], [held.refreshToken, next.refreshToken, next.refreshToken]);
});

test('refused, but the disk holds another sign-in: that one is taken, whatever its date says', async () => {
  const other = tokens('other', -5);
  save(other);
  assert.equal((await renewOnce(account(old), refuse, true)).refreshToken, other.refreshToken);
  save(old);
  await assert.rejects(renewOnce(account(old), refuse, true), { status: 400 });
});

test('another sign-in on disk is taken instead of a renewal, though its token ends earlier', async () => {
  const other = tokens('other', 1);
  save(other);
  const held = account({ ...old, expiresAt: Date.now() + 2 * HOUR });
  const got = await renewOnce(held, () => assert.fail('renewed a sign-in that was replaced'), true);
  assert.equal(got.refreshToken, other.refreshToken);
});

test('the lock of a killed process is removed when any other account renews, and one of a live process is not', async () => {
  const child = track(spawn(process.execPath, ['-e', '']));
  await new Promise(resolve => child.on('exit', resolve));
  const [dead, live] = ['d', 'e'].map(c => `${config}.${c.repeat(24)}.refresh`);
  writeFileSync(dead, `${JSON.stringify({ pid: child.pid, id: 'x' })}\n`);
  writeFileSync(live, `${JSON.stringify({ pid: process.ppid, id: 'y' })}\n`);
  await renewOnce(account(old), async () => tokens('new'), true);
  assert.deepEqual([existsSync(dead), existsSync(live)], [false, true]);
});

test('an account that was removed meanwhile is not written back', async () => {
  const empty = JSON.stringify({ proxy: {}, accounts: [] });
  await renewOnce(account(old), async () => {
    writeFileSync(config, empty);
    return tokens('new');
  }, true);
  assert.deepEqual(JSON.parse(readFileSync(config, 'utf8')).accounts, []);
});

test('a config that cannot be read: not renewed, and the reason quotes nothing of it', async () => {
  writeFileSync(config, '{"accounts":[{"refreshToken":"secret-secret" oops');
  const renew = () => assert.fail('renewed');
  const plain = err => /cannot be read and saved/.test(err.message) && !/secret/.test(err.message);
  await assert.rejects(renewOnce(account(old), renew, true), plain);
});

test('the lock is for this user only, names no token, and sets room aside', async () => {
  await renewOnce(account(old), async () => {
    const text = readFileSync(lock, 'latin1');
    assert(!text.includes(old.refreshToken) && !lock.includes(old.refreshToken));
    assert(statSync(lock).size > 64 * 1024);
    if (process.platform !== 'win32') assert.equal(statSync(lock).mode & 0o777, 0o600);
    return tokens('new');
  }, true);
});
