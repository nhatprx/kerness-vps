// The port the hooks arrive on, when the saved one cannot be used.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { Server } from 'node:net';
import { hookServer } from '../src/server/hook-server.mjs';
import { freePort } from './support/cleanup.mjs';

/** Makes listening on `port` fail with `code`, as the system would. Windows reserves ports that a test cannot pick. */
function refuse(t, port, code) {
  const real = Server.prototype.listen;
  t.mock.method(Server.prototype, 'listen', function listen(...args) {
    if (args[0] !== port) return real.apply(this, args);
    process.nextTick(() => this.emit('error', Object.assign(new Error(`listen ${code}`), { code })));
    return this;
  });
}

const start = port => hookServer({ port, secret: 'test', onAsk: async () => null, onOpen: async () => {} });

for (const code of ['EADDRINUSE', 'EACCES']) {
  test(`a saved port that fails with ${code} gives way to another`, async t => {
    const saved = await freePort();
    refuse(t, saved, code);
    const hook = await start(saved);
    t.after(() => hook.close());
    assert.notEqual(hook.port, saved);
    const answer = await fetch(`http://127.0.0.1:${hook.port}/`, { method: 'POST' });
    assert.equal(answer.status, 401);
  });
}

test('any other error of the saved port is reported', async t => {
  const saved = await freePort();
  refuse(t, saved, 'EPERM');
  await assert.rejects(start(saved), { code: 'EPERM' });
});
