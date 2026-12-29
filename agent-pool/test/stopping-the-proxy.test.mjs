// Starting and stopping the proxy's process. Windows is played here: there the engine is asked over IPC and waited for.
import { after, test } from 'node:test';
import assert from 'node:assert/strict';
import { existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { once } from 'node:events';
import { join } from 'node:path';
import { freePort, stopAll, throwawayFolder } from './support/cleanup.mjs';
import { ask, signInWorld } from './support/sign-in-world.mjs';
import { until } from './support/wait.mjs';

// Takes its time to end, and writes down what it was asked.
const SLOW = `
import { appendFileSync } from 'node:fs';
import { spawn } from 'node:child_process';
const note = x => appendFileSync(process.env.EVENTS_LOG, x + '\\n');
if (process.env.KEEPS_OUTPUT) spawn(process.execPath, ['-e', 'setTimeout(() => {}, 3000)'], { stdio: 'inherit', detached: true }).unref();
const end = how => { note(how); setTimeout(() => { note('done'); process.exit(0); }, 700); };
note('started');
process.on('SIGTERM', () => end('signal'));
process.on('message', m => end(m.type));
setInterval(() => {}, 1000);
`;
const dir = throwawayFolder(), engine = join(dir, 'engine'), log = join(dir, 'events');
mkdirSync(join(engine, 'src'), { recursive: true });
writeFileSync(join(engine, 'package.json'), '{"type":"module"}');
writeFileSync(join(engine, 'src', 'index.js'), SLOW);
writeFileSync(join(dir, 'agent-pool.json'), JSON.stringify({ proxy: { port: await freePort(), apiKey: 'made-up' }, accounts: [] }));
Object.assign(process.env, { AP_DATA_DIR: dir, AP_ENGINE_DIR: engine, EVENTS_LOG: log });
const { createProxyProcess } = await import('../src/server/proxy-process.mjs');

const events = () => (existsSync(log) ? readFileSync(log, 'utf8').trim().split('\n') : []);
const fresh = windows => {
  writeFileSync(log, '');
  return createProxyProcess({ onChange() {}, windows });
};
after(stopAll);

test('two starts at the same moment start one proxy', async () => {
  const proxy = fresh(false);
  assert.deepEqual(await Promise.all([proxy.start(), proxy.start()]), [null, 'The proxy is already running.']);
  await until('it runs', () => events().includes('started'));
  proxy.close();
  await until('it has ended', () => !proxy.running);
  assert.equal(events().filter(e => e === 'started').length, 1);
  assert.equal(await proxy.start(), null, 'and it can be started again');
  await until('it runs again', () => events().filter(e => e === 'started').length === 2);
  proxy.close();
  await until('it has ended', () => !proxy.running);
});

test('Windows: the engine is asked over IPC, once, and the end of the app waits for it', async () => {
  const proxy = fresh(true);
  assert.equal(await proxy.start(), null);
  await until('it runs', () => events().includes('started'));
  assert.equal(proxy.stop(), null);
  assert.equal(proxy.stop(), 'The proxy is already stopping.');
  await proxy.close();
  assert.deepEqual(events(), ['started', 'shutdown', 'done']);
  await until('it is known', () => !proxy.running);
  assert.equal(proxy.close(), undefined, 'nothing to wait for');
});

test('Windows: an engine that has ended is not waited for, though its output is still held open', async () => {
  const proxy = fresh(true);
  process.env.KEEPS_OUTPUT = '1';
  try { await proxy.start(); } finally { delete process.env.KEEPS_OUTPUT; }
  await until('it runs', () => events().includes('started'));
  proxy.stop();
  await once(proxy.output.child, 'exit');
  assert.equal(proxy.running, true, 'its output has not ended yet');
  assert.equal(proxy.close(), undefined);
  await until('it is known', () => !proxy.running);
});

test('elsewhere a signal is enough, and nobody waits', { skip: process.platform === 'win32' }, async () => {
  const proxy = fresh(false);
  await proxy.start();
  await until('it runs', () => events().includes('started'));
  assert.equal(proxy.close(), undefined);
  await until('it ends by itself', () => events().includes('done'));
  assert.deepEqual(events(), ['started', 'signal', 'done']);
});

test('the engine asked over IPC during a renewal: the new sign-in is on disk', async t => {
  const world = await signInWorld(t), { child } = await world.proxy(undefined, 'ipc');
  world.service.before = () => world.sleep(1500);
  ask(world.config.read().proxy.port, 'A').catch(() => {});
  await until('a renewal under way', () => world.service.renewals.length);
  const ended = once(child, 'exit');
  child.send({ type: 'shutdown' });
  child.send({ type: 'shutdown' });
  assert.deepEqual(await ended, [0, null], child.said);
  assert(world.config.read().accounts.every(world.service.alive), 'the sign-in on disk is not used up');
});
