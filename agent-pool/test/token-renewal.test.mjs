// Renewals of an account's sign-in with real engines: two proxies on one config, a command beside a proxy, a killed
// holder, a full disk, and a person who signs in meanwhile. The stand-in ends a sign-in when a used token comes again.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { once } from 'node:events';
import { chmodSync, readdirSync } from 'node:fs';
import { startApp } from './support/app-server.mjs';
import { ask, signInWorld } from './support/sign-in-world.mjs';

const locks = world => readdirSync(world.dir).filter(name => name.endsWith('.refresh'));
const unlimited = process.platform === 'win32' || process.getuid() === 0;

function healthy(world, renewals = 1) {
  assert.equal(world.service.renewals.length, renewals, 'renewals sent');
  assert(world.service.alive(world.config.row()), 'the sign-in on disk still works');
  assert.deepEqual(locks(world), [], 'no lock is left');
}

for (const [name, left] of [['due', 60_000], ['expired', -60_000]]) {
  for (const later of [0, 800]) {
    test(`two proxies, token ${name}, asked ${later} ms apart: one renewal, both answer`, async t => {
      const world = await signInWorld(t, { left });
      const one = await world.proxy(), two = await world.proxy();
      world.service.before = () => world.sleep(300);
      const answers = await Promise.all([one.ask(), world.sleep(later).then(two.ask)]);
      assert.deepEqual(answers.map(a => a.status), [200, 200]);
      await world.until('both use the new token', async () => (await one.ask()).by === 'renewed-1' && (await two.ask()).by === 'renewed-1');
      healthy(world);
    });
  }
}

test('a slow renewal elsewhere: a token that still works is used at once, an expired one waits', async t => {
  for (const [left, by] of [[60_000, '0'], [-60_000, 'renewed-1']]) {
    const world = await signInWorld(t, { left });
    const one = await world.proxy(), two = await world.proxy();
    world.service.accepts = '0';
    world.service.before = () => world.sleep(3000);
    const first = one.ask();
    await world.until('a renewal under way', () => world.service.renewals.length);
    const answer = await two.ask();
    assert.deepEqual([answer.status, answer.by], [200, by]);
    assert(left > 0 ? answer.ms < 1000 : answer.ms < 10_000, `took ${answer.ms} ms`);
    await first;
    healthy(world);
  }
});

test('the holder is killed before its renewal has left: the other one renews without a wait', async t => {
  const world = await signInWorld(t, { left: -60_000 });
  const one = await world.proxy(), two = await world.proxy();
  world.cutLine();
  one.ask().catch(() => {});
  await world.until('the lock', () => locks(world).length);
  await world.sleep(200);
  const gone = once(one.child, 'exit');
  one.child.kill('SIGKILL');
  await gone;
  world.mendLine();
  const answer = await two.ask();
  assert.deepEqual([answer.status, answer.by], [200, 'renewed-1']);
  assert(answer.ms < 5000, `took ${answer.ms} ms`);
  healthy(world);
});

test('a command that renews beside the proxy', async t => {
  const world = await signInWorld(t);
  const proxy = await world.proxy();
  world.service.before = () => world.sleep(500);
  const command = world.run(['accounts']), ended = once(command, 'exit');
  await world.until('a renewal under way', () => world.service.renewals.length);
  assert.equal((await proxy.ask()).status, 200);
  assert.deepEqual(await ended, [0, null], command.said);
  assert.equal((await proxy.ask()).by, 'renewed-1');
  healthy(world);
});

test('full disk: nothing is renewed, the account goes on while its token works and after there is room', async t => {
  const world = await signInWorld(t, { left: 8_000 });
  const proxy = await world.proxy();
  world.fillDisk();
  assert.equal((await proxy.ask()).by, '0');
  await world.sleep(Math.max(0, world.config.row().expiresAt - Date.now()) + 200);
  world.service.live.delete('refresh-0');           // the service no longer takes the expired token
  const refused = await proxy.ask();
  assert.notEqual(refused.status, 200);
  assert(!JSON.stringify(refused.answer).includes(world.dir), 'no path of this computer in the answer');
  world.service.live.add('refresh-0');
  assert.deepEqual(world.service.renewals, []);
  world.makeRoom();
  assert.equal((await proxy.ask()).by, 'renewed-1');
  assert.equal(proxy.child.exitCode, null);
  healthy(world);
});

test('a folder that cannot be written: nothing is renewed until it can', { skip: unlimited && 'this user can write anywhere' }, async t => {
  const world = await signInWorld(t);
  const proxy = await world.proxy();
  chmodSync(world.dir, 0o500);
  try {
    assert.equal((await proxy.ask()).by, '0');
    assert.deepEqual(world.service.renewals, []);
  } finally { chmodSync(world.dir, 0o700); }
  assert.equal((await proxy.ask()).by, 'renewed-1');
  healthy(world);
});

for (const reload of [true, false]) {
  test(`a person signs in again during a renewal${reload ? '' : ', and the proxy is not told'}: that sign-in stays`, async t => {
    const world = await signInWorld(t);
    const proxy = await world.proxy();
    let go;
    world.service.before = () => new Promise(resolve => { go = resolve; });
    const asked = proxy.ask();
    await world.until('a renewal under way', () => go);
    world.signInAgain();
    if (reload) await proxy.reload();
    go();
    assert.equal((await asked).status, 200);
    assert.equal((await proxy.ask()).by, 'again');
    assert.equal(world.config.row().refreshToken, 'refresh-again');
    healthy(world);
  });
}

test('the page says why an account stopped when its sign-in cannot be saved, and no longer once it can', async t => {
  const world = await signInWorld(t, { left: -60_000 });
  const env = { ...world.env, NODE_OPTIONS: `--import ${world.preload}` };
  const app = await startApp({ data: world.dir, config: world.config.read(), env });
  await app.startProxy();
  const port = world.config.read().proxy.port, shown = async () => (await app.api('/api/overview')).accounts[0].live.error;
  world.fillDisk();
  const refused = await ask(port);
  assert.equal(refused.status, 503);
  assert.match(refused.answer.error.message, /cannot be read and saved \(ENOSPC\)/);
  assert.match(await shown(), /^Its sign-in has expired and could not be renewed: .*\(ENOSPC\)\. Check for free disk space/);
  world.makeRoom();
  assert.equal((await ask(port)).status, 200);
  assert.equal(await shown(), null);
});

test('the page says why a sign-in that was refused needs a new one', async t => {
  const world = await signInWorld(t, { left: -60_000 });
  const env = { ...world.env, NODE_OPTIONS: `--import ${world.preload}` };
  const app = await startApp({ data: world.dir, config: world.config.read(), env });
  await app.startProxy();
  world.service.ended = true;
  await ask(world.config.read().proxy.port);
  assert.match((await app.api('/api/overview')).accounts[0].live.error, /^its sign-in was refused \(400\), so it needs a new one$/);
});

test('what stands in the way of a renewal is not quoted, neither on the page nor to the client', async t => {
  const world = await signInWorld(t, { left: -60_000 });
  const env = { ...world.env, NODE_OPTIONS: `--import ${world.preload}` };
  const app = await startApp({ data: world.dir, config: world.config.read(), env });
  await app.startProxy();
  world.service.blocked.add('refresh-0');
  const refused = await ask(world.config.read().proxy.port);
  const shown = (await app.api('/api/overview')).accounts[0].live.error;
  assert.equal(shown, 'Its sign-in has expired and could not be renewed: the sign-in service refused it (403).');
  assert.match(refused.answer.error.message, /the sign-in service refused it \(403\)/);
  assert(!/203\.0|someone|html/.test(JSON.stringify(refused.answer)), 'nothing of the page in the answer');
});

const echoes = {
  'a page of a firewall': token => [403, `<html>Your address 203.0.113.9, someone@example.com, is blocked. It sent ${token}</html>`],
  'the service itself': token => [400, JSON.stringify({ error: 'invalid_grant', error_description: `${token} of someone@example.com` })],
};
for (const [provider, path] of [['anthropic', '/v1/messages'], ['codex', '/backend-api/codex/responses']]) {
  for (const [who, refusal] of Object.entries(echoes)) {
    test(`${provider}: ${who} repeats the token, and nothing of it is in the log or the answer`, async t => {
      const world = await signInWorld(t, { left: -60_000 });
      world.config.change({ provider });
      const proxy = await world.proxy();
      world.service.blocked.add('refresh-0');
      world.service.refusal = refusal;
      const refused = await ask(world.config.read().proxy.port, 'A', path);
      assert.deepEqual(world.service.renewals, ['refresh-0']);
      assert(refused.status >= 400);
      await world.until('the log', () => /Token refresh failed for "A": the sign-in service refused it \(40[03]\)/.test(proxy.child.said));
      for (const text of [proxy.child.said, JSON.stringify(refused.answer)]) assert(!/203\.0|someone|html|refresh-0/.test(text), text);
    });
  }
}
