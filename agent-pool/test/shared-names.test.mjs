// A Claude and a Codex account named after one email: each is shown, used and changed as itself.
import { after, before, test } from 'node:test';
import assert from 'node:assert/strict';
import { matchAccounts } from '../engine/src/identity.js';
import { resolveAccountPin } from '../engine/src/server.js';
import { apiWorld } from './support/api-world.mjs';
import { silentUpstream } from './support/fake-api.mjs';

const NAME = 'me@example.com';
let w, upstream;
before(async () => {
  upstream = await silentUpstream();
  const tokens = { accessToken: 'made-up', refreshToken: 'made-up', expiresAt: Date.now() + 9e8 };
  const signedIn = { ...tokens, name: NAME, type: 'oauth', upstream: upstream.url };
  const accounts = [
    { ...signedIn, id: 'the-claude-one', priority: 0 }, { ...signedIn, id: 'the-codex-one', provider: 'codex', priority: 1 },
    { ...signedIn, id: 'another-codex', name: 'b@example.com', provider: 'codex', priority: 2 },
  ];
  w = await apiWorld({ real: true, config: { accounts, upstream: upstream.url } });
});
after(async () => {
  await w?.close();
  upstream?.close();
});

test('the engine takes an id for one account, and a name as before', () => {
  const accounts = [{ id: 'x', name: NAME }, { id: 'y', name: NAME }, { id: 'z', name: 'other (Acme)' }, { name: 'no id' }];
  assert.deepEqual(matchAccounts(accounts, 'y'), [accounts[1]]);
  assert.equal(matchAccounts(accounts, NAME).length, 2);
  assert.deepEqual(matchAccounts(accounts, 'other'), [accounts[2]]);
  assert.deepEqual(matchAccounts(accounts, undefined), [], 'an account without an id is not what nothing names');
  assert.deepEqual(['x', 'y', NAME, 'none'].map(q => resolveAccountPin({ accounts }, q)), [0, 1, 0, null]);
});

async function run(...args) {
  const { body } = await w.post('/api/run', { args });
  return (await w.events(body.id)).find(e => 'exit' in e).exit;
}
const rows = async () => (await w.get('/api/overview')).body.accounts;
const live = async () => Object.fromEntries((await rows()).map(a => [a.id, a.live]));

test('a command with the id changes that account only', async () => {
  assert.notEqual(await run('disable', NAME), 0, 'the name says too little');
  assert.equal(await run('disable', 'the-codex-one'), 0);
  assert.deepEqual((await rows()).map(a => a.disabled), [false, true, false]);
  assert.equal(await run('enable', 'the-codex-one'), 0);
});

test('with the proxy running, each shows its own state, and either can be put to use', async () => {
  await w.startProxy();
  await w.until('the status', async () => (await rows()).every(a => a.live));
  assert.equal(await run('switch', 'another-codex'), 0);
  let now = await live();
  assert.deepEqual([now['the-claude-one'].active, now['the-codex-one'].active, now['another-codex'].active], [true, false, true]);
  assert.equal(await run('switch', 'the-codex-one'), 0);
  now = await live();
  assert.deepEqual([now['the-claude-one'].active, now['the-codex-one'].active, now['another-codex'].active], [true, true, false]);
  assert.equal(await run('cordon', 'the-codex-one'), 0);
  await w.until('the proxy has it', async () => (await live())['the-codex-one'].unavailable === 'cordoned');
  assert.equal((await live())['the-claude-one'].unavailable, null);
});
