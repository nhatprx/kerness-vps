// Ending the app: at any moment of its start, and with a proxy that needs a while. Nothing is started any more, and
// nothing stays behind.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { once } from 'node:events';
import { existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { createServer } from 'node:net';
import { join } from 'node:path';
import { pathToFileURL } from 'node:url';
import { isolatedEnv, ROOT } from './support/app-server.mjs';
import { freePort, throwawayFolder, track } from './support/cleanup.mjs';
import { installFake, writeSetUp } from './support/remote-world.mjs';
import { until } from './support/wait.mjs';

const WATCH = pathToFileURL(join(ROOT, 'test', 'support', 'watch-spawns.mjs')).href;
const WAYS = {
  'the app asks': child => child.send({ type: 'shutdown' }),
  'the app goes away': child => child.disconnect(),
  'a signal': child => child.kill('SIGTERM'),
};
const WIN = process.platform === 'win32';
if (WIN) delete WAYS['a signal'];         // it ends a process there on the spot, without asking
const alive = pid => {
  try { return process.kill(pid, 0); } catch { return false; }
};

/** The app with remote access turned on. `engine` is a folder in place of the real engine, `busy` a port for the page. */
async function startApp({ engine, busy, more } = {}) {
  const dir = throwawayFolder(), data = join(dir, 'data'), remote = join(data, 'remote'), log = join(dir, 'events');
  const ui = busy ?? await freePort(), port = await freePort();
  mkdirSync(remote, { recursive: true });
  writeFileSync(join(data, 'agent-pool.json'), JSON.stringify({ proxy: { port, apiKey: 'made-up' }, accounts: [] }));
  installFake(remote);
  writeSetUp(remote, { enabled: true });
  const env = {
    ...isolatedEnv(dir), EVENTS_LOG: log, AP_DATA_DIR: data, UI_PORT: String(ui), TC_PORT: String(port),
    AP_TELEGRAM_API: 'http://127.0.0.1:9', ...(engine && { AP_ENGINE_DIR: engine(dir) }), ...more,
  };
  const child = track(spawn(process.execPath, ['--import', WATCH, join(ROOT, 'src', 'server', 'server.mjs')],
    { env, stdio: ['ignore', 'ignore', 'pipe', 'ipc'] }));
  let said = '';
  child.stderr.on('data', d => { said += d; });
  const app = { child, dir, url: `http://127.0.0.1:${ui}`, said: () => said };
  app.events = () => (existsSync(log) ? readFileSync(log, 'utf8') : '');
  app.tunnels = () => [...app.events().matchAll(/tunnel (\d+)/g)].map(m => Number(m[1]));
  app.ended = new Promise(r => { child.once('exit', (code, signal) => r({ code, signal })); });
  // Another program can take the port first. Then the app ends, and never says that it is ready.
  app.ready = Promise.race([once(child, 'message'), app.ended.then(() => { throw new Error(`It ended before it was ready: ${said}`); })]);
  app.ready.catch(() => {});               // not every test waits for it
  return app;
}

for (const [way, stop] of Object.entries(WAYS)) {
  test(`stopped during its start, nothing is started any more (${way})`, async () => {
    const app = await startApp();
    await until('stoppable', () => app.events().includes('stoppable'));
    stop(app.child);
    assert.deepEqual(await app.ended, { code: 0, signal: null }, app.said());
    assert.deepEqual(app.tunnels(), []);
    assert.equal(app.said(), '');
  });

  test(`stopped once it runs, the tunnel ends with it (${way})`, async () => {
    const app = await startApp();
    await until('the tunnel', () => app.tunnels().length);
    await app.ready;
    stop(app.child);
    assert.deepEqual(await app.ended, { code: 0, signal: null }, app.said());
    await until('the tunnel is gone', () => !app.tunnels().some(alive));
  });
}

test('a start on a port that is taken ends before it starts a tunnel', async () => {
  const other = createServer().listen(0, '127.0.0.1');
  await once(other, 'listening');
  const { port } = other.address(), app = await startApp({ busy: port });
  assert.deepEqual(await app.ended, { code: 1, signal: null });
  other.close();
  assert.equal(app.said(), `UI_PORT ${port} is busy; run with UI_PORT=<another port>.\n`);
  assert.deepEqual(app.tunnels(), []);
});

test('a start that fails once the tunnel runs ends the tunnel too', async () => {
  const app = await startApp({ more: { TAKE_PORT: '1' } });
  assert.deepEqual(await app.ended, { code: 1, signal: null });
  assert.match(app.said(), /^listen EADDRINUSE.*\n$/);
  assert.equal(app.tunnels().length, 1);
  await until('the tunnel is gone', () => !app.tunnels().some(alive));
});

/** Posts to the API as the page does. */
async function poster(app) {
  await app.ready;
  const token = (await (await fetch(app.url)).text()).match(/const TOKEN = '([^']+)'/)[1];
  return async path => {
    const answer = await fetch(app.url + path, { method: 'POST', headers: { 'x-ui-token': token }, body: '{}' });
    return { status: answer.status, ...(await answer.json()) };
  };
}

// Cloudflare may still have the tunnel then, and only what is kept here can remove it.
for (const moment of ['pause', 'cleanup', 'delete']) {
  test(`quitting while a tunnel is removed keeps it here, to be removed again (${moment})`, async () => {
    const app = await startApp(), remote = join(app.dir, 'data', 'remote');
    const calls = () => readFileSync(join(remote, 'calls.jsonl'), 'utf8');
    writeFileSync(join(remote, 'behave.json'), JSON.stringify({ [moment === 'delete' ? 'delete' : 'cleanup']: 'hang' }));
    const post = await poster(app), before = readFileSync(join(remote, 'remote.json'), 'utf8');
    await until('the tunnel', () => existsSync(join(remote, 'gateway')));
    assert.deepEqual(await post('/api/remote/remove'), { status: 202, ok: true });
    // The pause lasts 1.5 s: it has to end between the quit and the exit 0.3 s later.
    if (moment === 'pause') await new Promise(done => { setTimeout(done, 1350); });
    else await until(moment, () => calls().includes(`"${moment}"`));
    app.child.send({ type: 'shutdown' });
    assert.deepEqual(await app.ended, { code: 0, signal: null }, app.said());
    assert.equal(readFileSync(join(remote, 'remote.json'), 'utf8'), before);
    assert(existsSync(join(remote, 'tunnel.json')), 'its credentials are kept');
    if (moment !== 'delete') assert(!calls().includes('"delete"'), 'nothing was started after the quit');
  });
}

test('a step of the start that hangs does not hold the end longer than whoever stops the app waits', async () => {
  const waits = 3000;
  const module = pathToFileURL(join(ROOT, 'src', 'server', 'shutdown.mjs')).href;
  const script = `import { onShutdown, startUp } from ${JSON.stringify(module)};
    onShutdown(() => {});
    startUp([() => { process.send('hanging'); return new Promise(() => {}); }]);`;
  const child = track(spawn(process.execPath, ['--input-type=module', '-e', script], { stdio: ['ignore', 'ignore', 'inherit', 'ipc'] }));
  await once(child, 'message');
  const asked = Date.now();
  child.send({ type: 'shutdown' });
  assert.deepEqual(await once(child, 'exit'), [0, null]);
  assert(Date.now() - asked < waits, `ended after ${Date.now() - asked} ms, the app waits ${waits}`);
});

// Takes its time to end, and says when it was asked and when it is done.
const SLOW = `
import { appendFileSync } from 'node:fs';
const note = x => appendFileSync(process.env.EVENTS_LOG, x + '\\n');
note('proxy ' + process.pid);
const asked = () => { note('asked'); setTimeout(() => { note('done'); process.exit(0); }, 2000); };
process.on('SIGTERM', asked);
process.on('message', asked);          // how it is asked on Windows
setInterval(() => {}, 1000);
`;
function slowEngine(dir) {
  const engine = join(dir, 'engine'), real = name => JSON.stringify(pathToFileURL(join(ROOT, 'engine', 'src', name)).href);
  mkdirSync(join(engine, 'src'), { recursive: true });
  writeFileSync(join(engine, 'package.json'), '{"type":"module"}');
  for (const name of ['provider.js', 'dashboard.js', 'account-manager.js', 'config.js']) {
    writeFileSync(join(engine, 'src', name), `export * from ${real(name)};\n`);
  }
  writeFileSync(join(engine, 'src', 'index.js'), SLOW);
  return engine;
}

test('a proxy that needs a while is asked once, ends by itself, and is not started again meanwhile', async () => {
  const app = await startApp({ engine: slowEngine });
  const post = await poster(app);
  assert.deepEqual(await post('/api/proxy/start'), { status: 200, ok: true });
  await until('the proxy', () => app.events().includes('proxy '));
  assert.deepEqual(await post('/api/proxy/stop'), { status: 200, ok: true });
  assert.deepEqual(await post('/api/proxy/stop'), { status: 409, error: 'The proxy is already stopping.' });
  app.child.send({ type: 'shutdown' });
  let answer = await post('/api/proxy/start');
  while (answer.status === 409) answer = await post('/api/proxy/start');     // until the app has heard it
  assert.deepEqual(answer, { status: 503, error: 'Agent Pool is closing.' });
  if (!WIN) app.child.kill('SIGTERM');
  assert.deepEqual(await app.ended, { code: 0, signal: null }, app.said());
  await until('ended by itself', () => app.events().includes('done'));
  assert.equal(app.events().split('\n').filter(e => e === 'asked').length, 1);
});
