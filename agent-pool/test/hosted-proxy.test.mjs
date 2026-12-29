// On a server nobody is there to turn the proxy on: it runs while there is an account, unless it was turned off.
import { after, test } from 'node:test';
import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { ACCOUNT, hostedWorld, POOL_KEY } from './support/hosted-world.mjs';
import { stopAll } from './support/cleanup.mjs';
import { sleep, until } from './support/wait.mjs';

const CONFIG = { proxy: { apiKey: POOL_KEY }, accounts: [ACCOUNT] };
after(stopAll);

/** The process of the proxy, or null. */
const pidOf = w => {
  const all = execFileSync('ps', ['-eo', 'pid=,ppid=,args='], { encoding: 'utf8' }).split('\n').map(l => l.trim().split(/\s+/));
  const row = all.find(([, parent, ...args]) => parent === String(w.child.pid) && args.includes('server'));
  return row ? Number(row[0]) : null;
};

test('it starts with the first account', { timeout: 90_000 }, async t => {
  const w = await hostedWorld();
  t.after(w.close);
  await sleep(2500);
  assert.equal((await w.overview()).up, false, 'nothing to run for yet');
  const early = await w.post('/api/proxy/start');
  assert.equal(early.status, 409);
  assert.match(early.body.error, /Add an account first/);
  const job = await w.job(['login', '--api']);
  await job.says(/API key:/);
  await job.answer('sk-ant-api03-made-up-key-for-this-test');
  assert.equal((await job.ended()).exit, 0, job.said);
  await w.up();
});

test('it comes back after a crash, stays off when turned off, and starts when asked', { timeout: 120_000 }, async t => {
  const w = await hostedWorld({ config: CONFIG });
  t.after(w.close);
  await w.up();
  const first = pidOf(w);
  assert(first, 'the proxy is a program of the app');
  process.kill(first, 'SIGKILL');
  await until('another proxy', () => pidOf(w) && pidOf(w) !== first, 20_000);
  await w.up();

  assert.equal((await w.post('/api/proxy/stop')).status, 200);
  await w.up(false);
  await sleep(4000);
  assert.equal(pidOf(w), null, 'it stays off');
  await w.restart();
  await sleep(4000);
  assert.equal(pidOf(w), null, 'also after a restart');

  assert.equal((await w.post('/api/proxy/start')).status, 200);
  await w.up();
  await w.restart();
  await w.up();
});

test('one that cannot run is tried less and less often, and runs again once it can', { timeout: 120_000 }, async t => {
  const w = await hostedWorld({ config: CONFIG, env: { NODE_OPTIONS: '' } });
  t.after(w.close);
  await w.up();
  // The port is taken: every start ends at once.
  const { createServer } = await import('node:net');
  assert.equal((await w.post('/api/proxy/stop')).status, 200);
  await until('the proxy is gone', () => pidOf(w) === null);
  const taken = await new Promise(done => { const s = createServer(c => c.destroy()).listen(w.port, '127.0.0.1', () => done(s)); });
  await w.post('/api/proxy/start');
  const seen = new Set(), end = Date.now() + 16_000;
  while (Date.now() < end) {
    const pid = pidOf(w);
    if (pid) seen.add(pid);
    await sleep(50);
  }
  assert(seen.size <= 5, `${seen.size} starts in 16 seconds`);
  assert.equal(w.child.exitCode, null, 'the app itself goes on');
  await new Promise(done => { taken.close(done); });
  await w.post('/api/proxy/start');
  await w.up();
});
