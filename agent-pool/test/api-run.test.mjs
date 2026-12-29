// The command policy of /api/run and /api/capture, the jobs, and the managed proxy (with a stand-in engine).
import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { ROOT } from './support/app-server.mjs';
import { apiWorld } from './support/api-world.mjs';

let w;
before(async () => { w = await apiWorld(); });
after(() => w?.close());

const blocked = (cmd, why) => `"${cmd}" is blocked: ${why}`;
const INSTALL = cmd => `${cmd} --install/--uninstall writes outside agent-pool (shell rc / ~/.codex). Only printing is allowed.`;
const SERVICE = 'service install/uninstall would replace the service of another teamclaude on this computer. '
  + 'Only status/print are allowed.';
const REFUSALS = [
  [['server'], blocked('server', 'Use the power button in the header.')],
  [['run'], blocked('run', 'Needs a real terminal. Copy the command from Settings → Connect.')],
  [['attach'], blocked('attach', 'Needs a real terminal.')],
  [['dashboard'], blocked('dashboard', 'The browser dashboard is turned off; this app shows the same information.')],
  [['update'], blocked('update', 'Updating the global install would affect another teamclaude on this computer.')],
  [['callback'], blocked('callback', 'Syncing tokens between installs could clash with the running proxy.')],
  [['statusline'], blocked('statusline', 'Only used inside Claude Code.')],
  [['stop-hook'], blocked('stop-hook', 'Only used inside Claude Code.')],
  [['frobnicate'], 'Command not allowed: frobnicate'],
  [['--version'], 'Command not allowed: --version'],
  [['alias', '--install'], INSTALL('alias')],
  [['codex-config', 'x', '--uninstall'], INSTALL('codex-config')],
  [['service'], SERVICE],
  [['service', 'bogus'], SERVICE],
  [['version', 'a\u0000b'], 'Invalid argument.'],
  [['version', 'a'.repeat(4001)], 'Invalid argument.'],
  [['version', ...Array(40).fill('a')], 'Empty or too long command.'],
];

test('every kind of refusal, on both ways to run', async () => {
  for (const path of ['/api/run', '/api/capture']) {
    for (const [args, error] of REFUSALS) {
      assert.deepEqual(await w.post(path, { args }), { status: 400, body: { error } }, `${path} ${args.slice(0, 3)}`);
    }
  }
});

test('at the limits a command still runs', async () => {
  for (const args of [['version', 'a'.repeat(4000)], ['version', ...Array(39).fill('a')], ['service', 'status']]) {
    const r = await w.post('/api/capture', { args });
    assert.deepEqual(r, { status: 200, body: { code: 0, out: `stub ${JSON.stringify(args)}\n`, err: 'stub-err\n' } });
  }
});

const output = events => events.map(e => e.t || '').join('');

test('a job streams its output and its exit code', async () => {
  const { status, body } = await w.post('/api/run', { args: ['version'] });
  assert.equal(status, 200);
  assert.match(body.id, /^\d+$/);
  const events = await w.events(body.id);
  assert.match(output(events), /stub \["version"\]/);
  assert.match(output(events), /stub-err/);
  assert.deepEqual(events.at(-1), { exit: 0 });
  assert.deepEqual(await w.post(`/api/jobs/${body.id}/stdin`, { text: 'x' }), { status: 404, body: { error: 'job not running' } });
  assert.deepEqual(await w.post(`/api/jobs/${body.id}/kill`, {}), { status: 200, body: { ok: true } });
});

test('text is written to a running job', async () => {
  const { id } = (await w.post('/api/run', { args: ['help', 'wait'] })).body;
  const events = w.events(id);
  assert.deepEqual(await w.post(`/api/jobs/${id}/stdin`, { text: 42 }), { status: 200, body: { ok: true } });
  assert.match(output(await events), /got 42\n/);
  assert.deepEqual((await events).at(-1), { exit: 3 });
});

test('a running job is killed', async () => {
  const { id } = (await w.post('/api/run', { args: ['help', 'wait'] })).body;
  const events = w.events(id);
  assert.deepEqual(await w.post(`/api/jobs/${id}/kill`, ''), { status: 200, body: { ok: true } });
  assert.deepEqual((await events).at(-1), { exit: null });
});

async function checkProxyStream() {
  const r = await fetch(`${w.url}/api/proxy/stream?token=${w.token}`, { signal: AbortSignal.timeout(10_000) });
  assert.equal(r.status, 200);
  assert.equal(r.headers.get('content-type'), 'text/event-stream');
  assert.equal(r.headers.get('cache-control'), 'no-store');
  const reader = r.body.getReader();
  const { value } = await reader.read();
  assert.match(new TextDecoder().decode(value), /^data: \{"t":".*stub/);
  await reader.cancel();
}

test('the proxy is started and stopped, and keeps the computer awake meanwhile', async () => {
  const state = async () => (await w.get('/api/overview')).body;
  const ok = { status: 200, body: { ok: true } };
  await w.post('/api/awake', { on: true });
  assert.deepEqual(await w.post('/api/proxy/start', {}), ok);
  assert.deepEqual(await w.post('/api/proxy/start', {}), { status: 409, body: { error: 'The proxy is already running.' } });
  const running = await state();
  assert.deepEqual([running.managed, running.up, typeof running.pid, typeof running.startedAt], [true, false, 'number', 'number']);
  if (process.platform === 'darwin') assert.equal(running.awake.active, true);
  await checkProxyStream();
  assert.deepEqual(await w.post('/api/proxy/stop', {}), ok);
  const stopped = await w.until('stopped', async () => {
    const o = await state();
    return !o.managed && o;
  });
  assert.deepEqual([stopped.pid, stopped.awake.wanted, stopped.awake.active], [null, true, false]);
  await w.post('/api/awake', { on: false });
});

test('the real engine answers version', async () => {
  const real = await apiWorld({ real: true });
  try {
    const { version } = JSON.parse(readFileSync(join(ROOT, 'engine', 'package.json'), 'utf8'));
    const captured = await real.post('/api/capture', { args: ['version'] });
    assert.deepEqual(captured, { status: 200, body: { code: 0, out: `${version}\n`, err: '' } });
    const { id } = (await real.post('/api/run', { args: ['version'] })).body;
    assert.deepEqual(await real.events(id), [{ t: `${version}\n` }, { exit: 0 }]);
  } finally {
    await real.close();
  }
});
