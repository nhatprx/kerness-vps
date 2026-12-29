// "Stop when out of quota" in the engine: it also stops when the chosen accounts cannot serve as they are signed out or refused.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { AccountManager } from '../engine/src/account-manager.js';
import { stopResponse, stopVerdict } from '../engine/src/stop-guard.js';

const HOUR = 3_600_000;
const spent = a => Object.assign(a.quota, { unified5h: 1, unified5hReset: Date.now() + HOUR });
const signedOut = a => { a.status = 'error'; };

/** Three accounts, of which the first two are chosen. `changes` is what happened to each. */
function verdict(mode, ...changes) {
  const names = ['one', 'two', 'three'];
  const manager = new AccountManager(names.map(name => ({
    id: name, name, type: 'oauth', accountUuid: name, accessToken: 'made-up', refreshToken: 'made-up', expiresAt: Date.now() + HOUR,
  })), 0.98);
  manager.stopWhenOut = { mode, accounts: ['one', 'two'] };
  changes.forEach((change, i) => change?.(manager.accounts[i]));
  return stopVerdict(manager, 'anthropic', null);
}

test('all: it stops once none of the chosen accounts can serve, whatever the reason', () => {
  assert.equal(verdict('all'), null);
  assert.equal(verdict('all', spent), null);
  assert.equal(verdict('all', signedOut), null);
  assert.deepEqual(verdict('all', spent, spent).accounts, ['one', 'two']);
  assert.deepEqual(verdict('all', spent, signedOut).accounts, ['one']);
  assert.deepEqual(verdict('all', signedOut, signedOut), { accounts: ['one', 'two'], mode: 'all', until: null, unusable: true });
});

test('any: only a spent quota stops it', () => {
  assert.equal(verdict('any', signedOut, signedOut), null);
  assert.deepEqual(verdict('any', spent).accounts, ['one']);
});

test('what the agent is told names the reason', () => {
  const said = v => stopResponse(v).body.error.message;
  assert.match(said(verdict('all', signedOut, signedOut)), /"one", "two" cannot be used \(signed out or refused\), and the pool is set to stop then\. Change/);
  assert.match(said(verdict('any', spent)), /"one" is out of quota, and the pool is set to stop then\. Quota resets at/);
});
