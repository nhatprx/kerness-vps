// On a server any other user can take the port of the proxy while the proxy is not there. He must not be sent a key.
import { after, test } from 'node:test';
import assert from 'node:assert/strict';
import { rmSync, writeFileSync } from 'node:fs';
import { createServer } from 'node:http';
import { join } from 'node:path';
import { isOwnPort, listensAs } from '../src/server/own-port.mjs';
import { ACCOUNT, ask, hostedWorld, POOL_KEY } from './support/hosted-world.mjs';
import { freePort, listen, stopAll } from './support/cleanup.mjs';
import { sleep } from './support/wait.mjs';

after(stopAll);

test('a port is ours when our user listens on it, on 127.0.0.1', async () => {
  const row = (address, state, uid) => `   0: ${address} 00000000:0000 ${state} 00000000:00000000 00:00000000 00000000 ${uid}        0 12345 1 0\n`;
  const head = '  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n';
  const ours = head + row('0100007F:0D8B', '0A', 7) + row('0100007F:0D8A', '0A', 1001);
  assert.equal(listensAs(1001, 3466, ours), true);
  assert.equal(listensAs(1001, 80, head + row('0100007F:0050', '0A', 1001)), true);
  for (const [address, state, uid] of [
    ['0100007F:0D8A', '0A', 7], ['0100007F:0D8A', '01', 1001], ['00000000:0D8A', '0A', 1001], ['0100007F:0D8B', '0A', 1001],
  ]) assert.equal(listensAs(1001, 3466, head + row(address, state, uid)), false, `${address} ${state} ${uid}`);
  assert.equal(listensAs(1001, 3466, head), false);

  const server = createServer(), { port, close } = await listen(server);
  assert.equal(await isOwnPort(port), true);
  close();
  assert.equal(await isOwnPort(await freePort()), false);
});

/** Whoever took the port. It answers everything and keeps what it was sent. */
async function stranger(port) {
  const got = [];
  const server = createServer((req, res) => {
    got.push(`${req.method} ${req.url} ${req.headers['x-api-key']}`);
    res.writeHead(200, { 'content-type': 'application/json' }).end('{"ok":true,"accounts":[]}');
  });
  server.on('upgrade', (req, socket) => {
    got.push(`upgrade ${req.url} ${req.headers['x-api-key']}`);
    socket.destroy();
  });
  const places = [server];
  await new Promise(done => { server.listen(port, '127.0.0.1', done); });
  // localhost can also mean ::1.
  const six = createServer((req, res) => server.emit('request', req, res));
  await new Promise(done => { six.once('error', done).listen(port, '::1', () => done(places.push(six))); });
  return { got, leave: () => Promise.all(places.map(s => new Promise(done => { s.close(done); s.closeAllConnections(); }))) };
}

test('a stranger on the port of the proxy is sent nothing, and the proxy starts once he is gone', { timeout: 120_000 }, async t => {
  let mark;
  const w = await hostedWorld({
    config: { proxy: { apiKey: POOL_KEY }, accounts: [ACCOUNT] }, preloads: ['other-user.mjs'],
    prepare(world) {
      mark = world.env.OTHER_USER = join(world.dir, 'other-user');
    },
  });
  t.after(w.close);
  await w.up();
  const key = await w.device('Laptop');
  assert.equal((await w.message(key)).status, 200);
  assert.equal((await w.post('/api/proxy/stop')).status, 200);
  await w.up(false);

  writeFileSync(mark, '');
  const { got, leave } = await stranger(w.port);
  t.after(leave);
  const o = await w.overview();
  assert.deepEqual([o.up, o.managed, o.current], [false, false, null]);
  const refused = await w.message(key);
  assert.equal(refused.status, 503, refused.text);
  const upgrade = await ask(w.shareSocket, '/backend-api/codex/responses', { headers: { 'x-api-key': key, connection: 'Upgrade', upgrade: 'websocket' } });
  assert.equal(upgrade.status, 503);
  // What changes something tells the proxy, or asks it.
  await w.device('Tablet');
  assert.equal((await w.post('/api/remote/device-remove', { name: 'Tablet' })).status, 200);
  assert.equal((await w.post('/api/accounts/auto-order', { on: true })).status, 200);
  assert.equal((await w.post('/api/stop-rule', { mode: 'all', accounts: [ACCOUNT.id] })).status, 200);
  assert.equal((await w.get('/api/telegram')).status, 200);
  for (const args of [['status'], ['switch'], ['switch', 'a@example.com'], ['release', 'a@example.com'], ['local', 'status'], ['disable', 'a@example.com'],
    ['enable', 'a@example.com'], ['switch', '--session', '11111111-2222-4333-8444-555555555555', '--to', 'a@example.com']]) {
    const { body } = await w.post('/api/capture', { args });
    assert.doesNotMatch(body.out + body.err, /Reloaded|Switched|Released/, args.join(' '));
  }
  const job = await w.job(['login', '--api']);
  await job.says(/API key:/);
  await job.answer('sk-ant-api03-made-up-key-for-this-test');
  assert.equal((await job.ended()).exit, 0, job.said);
  const start = await w.post('/api/proxy/start');
  assert.equal(start.status, 409);
  assert.match(start.body.error, /Something else is listening/);
  await sleep(1500);                                // the timers for alerts have looked too
  assert.deepEqual(got, []);

  await leave();
  rmSync(mark);
  await w.post('/api/proxy/start');
  await w.up();
  assert.equal((await w.message(key)).status, 200);
});

test('commands find our own proxy, also when a stranger is on ::1', { timeout: 60_000 }, async t => {
  const w = await hostedWorld({ config: { proxy: { apiKey: POOL_KEY }, accounts: [ACCOUNT] } });
  t.after(w.close);
  await w.up();
  const got = [];
  const six = createServer((req, res) => { got.push(req.headers['x-api-key']); res.end('{}'); });
  t.after(() => { six.close(); six.closeAllConnections(); });
  await new Promise(done => { six.once('error', done).listen(w.port, '::1', done); });
  assert.match((await w.post('/api/capture', { args: ['switch', 'a@example.com'] })).body.out, /Switched to/);
  assert.match((await w.post('/api/capture', { args: ['disable', 'a@example.com'] })).body.out, /Reloaded running server/);
  assert.deepEqual(got, []);
});
