// Whose sign-in the disk ends up with, when a renewal meets another one: of a person, of another process, or of a second
// row with the same sign-in. The newest one stays, and no token is sent twice.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { once } from 'node:events';
import { writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { signInWorld } from './support/sign-in-world.mjs';

test('a person signs in right after the proxy saved a renewal: that sign-in stays', async t => {
  const world = await signInWorld(t), proxy = await world.proxy();
  world.signInAfterSave();
  assert.equal((await proxy.ask()).status, 200);
  await world.sleep(500);
  assert.equal(world.config.row().refreshToken, 'refresh-again');
});

test('the accounts command waits for a slow account: a sign-in on another one meanwhile stays', async t => {
  const world = await signInWorld(t);
  world.addAccounts(['b']);
  world.service.before = token => world.sleep(token === 'refresh-b' ? 2500 : 50);
  const command = world.run(['accounts']), ended = once(command, 'exit');
  await world.until('A is saved', () => world.config.row().refreshToken.startsWith('refresh-renewed'));
  world.signInAgain();
  assert.deepEqual(await ended, [0, null], command.said);
  assert.equal(world.config.row().refreshToken, 'refresh-again');
  assert(world.config.read().accounts.every(world.service.alive));
});

test('another sign-in on disk is the newer one, also with an earlier end: it is used, and renewed when it has expired', async t => {
  for (const [left, by, renewals] of [[3_600_000, 'other', []], [-7_200_000, 'renewed-1', ['refresh-other']]]) {
    const world = await signInWorld(t, { left: 240_000 }), proxy = await world.proxy();
    // The proxy's own token ends later than the one on disk, and the service takes neither of its tokens any more.
    world.service.live.delete('refresh-0');
    world.service.issue('other');
    if (left < 0) world.config.change({ expiresAt: Date.now() + left });
    world.config.change({ accessToken: 'access-other', refreshToken: 'refresh-other', expiresAt: Date.now() + Math.min(left, 200_000) });
    const answer = await proxy.ask();
    assert.deepEqual([answer.status, answer.by], [200, by]);
    assert.deepEqual(world.service.renewals, renewals);
    assert(world.service.alive(world.config.row()));
  }
});

test('one sign-in in two rows, asked at once: one renewal, and both rows get it', async t => {
  const world = await signInWorld(t, { left: -60_000 });
  world.addTwin();
  const proxy = await world.proxy();
  world.service.before = () => world.sleep(300);
  const answers = await Promise.all([proxy.ask('A'), proxy.ask('Z')]);
  assert.deepEqual(answers.map(a => [a.status, a.by]), [[200, 'renewed-1'], [200, 'renewed-1']]);
  assert.deepEqual(world.service.renewals, ['refresh-0']);
  assert(world.config.read().accounts.every(world.service.alive));
});

test('a reload while a renewal waits for the other engine: the used token is not sent again', async t => {
  const world = await signInWorld(t, { left: -60_000 }), one = await world.proxy(), two = await world.proxy();
  world.service.before = () => world.sleep(1000);
  const first = one.ask();
  await world.until('a renewal under way', () => world.service.renewals.length);
  let answered = false;
  const reloading = (async () => {
    while (!answered) {
      await two.reload();
      await world.sleep(5);
    }
  })();
  const answers = await Promise.all([first, two.ask()]);
  answered = true;
  await reloading;
  assert.deepEqual(answers.map(a => [a.status, a.by]), [[200, 'renewed-1'], [200, 'renewed-1']]);
  assert.deepEqual(world.service.renewals, ['refresh-0']);
  assert(world.service.alive(world.config.row()));
});

/** Two rows with one sign-in; while the first is renewed, `change` edits the config and the proxy reads it again. */
async function changedMeanwhile(t, change) {
  const world = await signInWorld(t);
  world.addTwin();
  const proxy = await world.proxy();
  world.service.before = () => world.sleep(1000);
  const asked = proxy.ask('A').catch(() => {});
  await world.until('a renewal under way', () => world.service.renewals.length);
  change(world);
  await proxy.reload();
  return { world, proxy, asked };
}
const tokensOnDisk = world => world.config.read().accounts.map(row => row.refreshToken);

test('two rows with one sign-in, and a person signs in on the first during the renewal: the second gets the renewed one', async t => {
  const { world, proxy, asked } = await changedMeanwhile(t, w => w.signInAgain());
  await asked;
  await world.sleep(300);
  assert.deepEqual(tokensOnDisk(world), ['refresh-again', 'refresh-renewed-1']);
  assert.equal((await proxy.ask('Z')).status, 200);
  assert.deepEqual(world.service.renewals, ['refresh-0']);
});

test('a person signs in on both rows during the renewal: both keep the new sign-in', async t => {
  const { world, asked } = await changedMeanwhile(t, w => {
    w.signInAgain();
    const whole = w.config.read(), { accessToken, refreshToken, expiresAt } = whole.accounts[0];
    Object.assign(whole.accounts[1], { accessToken, refreshToken, expiresAt });
    w.config.write(whole);
  });
  await asked;
  await world.sleep(300);
  assert.deepEqual(tokensOnDisk(world), ['refresh-again', 'refresh-again']);
});

test('an account becomes a long-lived one during its renewal: rows without a refresh token are left alone', async t => {
  const { world, asked } = await changedMeanwhile(t, w => {
    const whole = w.config.read(), end = Date.now() + 9_000 * 3_600_000;
    whole.accounts[1] = { id: 'k', name: 'K', type: 'apikey', apiKey: 'made-up', refreshToken: null };
    delete whole.accounts[0].refreshToken;
    Object.assign(whole.accounts[0], { accessToken: 'access-long', longLived: true, expiresAt: end });
    w.config.write(whole);
  });
  await asked;
  await world.sleep(300);
  const [first, key] = world.config.read().accounts;
  assert.deepEqual([first.accessToken, first.refreshToken ?? null], ['access-long', null]);
  assert.deepEqual(key, { id: 'k', name: 'K', type: 'apikey', apiKey: 'made-up', refreshToken: null });
});

test('an account is removed during its renewal, then the proxy stops: the other row gets the sign-in',
  { skip: process.platform === 'win32' && 'a signal ends a process at once there' }, async t => {
    const { world, proxy } = await changedMeanwhile(t, w => {
      const whole = w.config.read();
      whole.accounts.shift();
      w.config.write(whole);
    });
    const ended = once(proxy.child, 'exit');
    proxy.child.kill('SIGTERM');
    assert.deepEqual(await ended, [0, null], proxy.child.said);
    assert.deepEqual(tokensOnDisk(world), ['refresh-renewed-1']);
  });

test('an account that reads its sign-in from a file: a newer one there comes before an old one in its row', async t => {
  const world = await signInWorld(t, { left: -7_200_000 }), file = join(world.dir, 'made-up-login.json');
  world.service.issue('file');
  world.service.live.delete('refresh-0');
  const login = { accessToken: 'access-file', refreshToken: 'refresh-file', expiresAt: Date.now() + 200_000 };
  writeFileSync(file, JSON.stringify({ claudeAiOauth: login }));
  world.config.change({ importFrom: file });
  const proxy = await world.proxy();
  assert.equal((await proxy.ask()).status, 200);
  assert.deepEqual(world.service.renewals, ['refresh-file']);
});
