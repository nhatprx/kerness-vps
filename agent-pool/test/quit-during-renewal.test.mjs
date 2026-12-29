// Quitting while a sign-in is renewed: the new token reaches the disk, the port is free at once, and the wait has an end.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { once } from 'node:events';
import { startApp } from './support/app-server.mjs';
import { exited } from './support/cleanup.mjs';
import { ask, signInWorld } from './support/sign-in-world.mjs';

const onWindows = process.platform === 'win32', windows = onWindows && 'a signal ends a process at once there';
const saved = world => world.config.read().accounts.every(world.service.alive);

/** A request that makes the proxy renew a token. Its own answer is cut by the quit. */
const askFor = (port, account) => { ask(port, account).catch(() => {}); };
const portOf = world => world.config.read().proxy.port;

async function portFree(world, url) {
  const start = Date.now();
  await world.until('a free port', () => fetch(url).then(() => false, () => true));
  return Date.now() - start;
}

/** `renewal`: gives the promise the token endpoint waits for before it answers. */
async function quitDuring(t, renewal) {
  const world = await signInWorld(t), proxy = await world.proxy();
  world.service.before = () => renewal(world);
  askFor(portOf(world), 'A');
  await world.until('a renewal under way', () => world.service.renewals.length);
  const start = Date.now(), ended = once(proxy.child, 'exit');
  proxy.child.kill('SIGTERM');
  const free = await portFree(world, `http://127.0.0.1:${portOf(world)}`);
  assert(free < 1500, `the port was free after ${free} ms`);
  assert(!exited(proxy.child), 'it still waits for the renewal');
  assert.deepEqual(await ended, [0, null], proxy.child.said);
  return { world, ms: Date.now() - start };
}

test('the engine is stopped during a renewal: the new sign-in is on disk', { skip: windows }, async t => {
  const { world, ms } = await quitDuring(t, world => world.sleep(4000));
  assert(saved(world), 'the sign-in on disk is not used up');
  assert(ms < 7000, `ended after ${ms} ms`);
});

test('a renewal that is never answered holds the engine for 10 s at most', { skip: windows }, async t => {
  const { ms } = await quitDuring(t, () => new Promise(() => {}));
  assert(ms > 9000 && ms < 12_000, `ended after ${ms} ms`);
});

/** The app as a person runs it, with its proxy, on the made-up accounts of `world`. */
async function appOf(world) {
  const env = { ...world.env, NODE_OPTIONS: `--import ${world.preload}` };
  const app = await startApp({ data: world.dir, config: world.config.read(), env });
  await app.startProxy();
  return app;
}

test('the app quits during the renewals of three accounts: all are saved, and the app waits only on Windows', async t => {
  const world = await signInWorld(t);
  world.addAccounts(['b', 'c']);
  const app = await appOf(world), asked = world.service.renewals;
  // They end one after the other, so the log lines of the first two meet an output that nobody reads any more.
  world.service.before = () => world.sleep(1000 + 1000 * asked.length);
  for (const [i, name] of ['A', 'B', 'C'].entries()) {
    askFor(portOf(world), name);
    await world.until(`the renewal of ${name}`, () => asked.length === i + 1);
  }
  const start = Date.now();
  await app.close();
  assert(Date.now() - start < (onWindows ? 8000 : 2000), `the app took ${Date.now() - start} ms`);
  await portFree(world, app.proxyUrl);
  await world.until('all sign-ins on disk', () => saved(world), 8000);
});

test('Stop pressed twice, then the app quits: the renewal is still saved', async t => {
  const world = await signInWorld(t);
  const app = await appOf(world);
  world.service.before = () => world.sleep(3000);
  askFor(portOf(world), 'A');
  await world.until('a renewal under way', () => world.service.renewals.length);
  assert.equal((await app.api('/api/proxy/stop', {})).ok, true);
  assert.match((await app.api('/api/proxy/stop', {})).error, /already stopping/);
  await app.close();
  await world.until('the sign-in on disk', () => saved(world), 8000);
});

for (const signal of ['SIGINT', 'SIGTERM', 'SIGHUP']) {
  test(`a second signal, ${signal}, does not cut a renewal short`, { skip: windows }, async t => {
    const world = await signInWorld(t), proxy = await world.proxy();
    world.service.before = () => world.sleep(1500);
    askFor(portOf(world), 'A');
    await world.until('a renewal under way', () => world.service.renewals.length);
    const ended = once(proxy.child, 'exit');
    proxy.child.kill('SIGINT');
    await world.sleep(300);
    proxy.child.kill(signal);
    assert.deepEqual(await ended, [0, null], proxy.child.said);
    assert(saved(world), 'the sign-in on disk is not used up');
  });
}

test('no renewal starts once the engine is stopping: not for the next account after a failure', { skip: windows }, async t => {
  const world = await signInWorld(t, { left: -60_000 });
  world.addAccounts(['b', 'c']);
  const proxy = await world.proxy(), asked = world.service.renewals;
  world.service.blocked.add('refresh-0');
  // C keeps the engine waiting when A fails and its request goes on to B, whose answer would come too late.
  world.service.before = token => world.sleep({ 'refresh-0': 1000, 'refresh-c': 3000 }[token] ?? 60_000);
  askFor(portOf(world));
  askFor(portOf(world), 'C');
  await world.until('two renewals under way', () => asked.length === 2);
  const start = Date.now(), ended = once(proxy.child, 'exit');
  proxy.child.kill('SIGTERM');
  await ended;
  assert.deepEqual([...asked].sort(), ['refresh-0', 'refresh-c']);
  assert(saved(world), 'no sign-in is used up');
  assert(Date.now() - start < 5000, 'it does not wait for more');
});
