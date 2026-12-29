// The socket that open editors talk to the app over: lines that are not what it expects are passed over.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { connect } from 'node:net';
import { join } from 'node:path';
import { createRoutes } from '../src/server/routes.mjs';
import { throwawayFolder } from './support/cleanup.mjs';
import { until } from './support/wait.mjs';

const skip = process.platform === 'win32' && 'it is a pipe there';

test('odd lines are passed over and the chat after them is known', { skip }, async t => {
  const sock = join(throwawayFolder(), 's'), routes = createRoutes({ sock, before: async () => {} });
  await routes.listen();
  const editor = connect(sock);
  t.after(() => {
    editor.destroy();
    routes.close();
  });
  for (const line of ['null', '1', '"x"', '[]', '{', '', '{"ack":7}', '{"models":"x"}']) editor.write(`${line}\n`);
  editor.write('{"hello":1,"session":"a"}\n');
  await until('the chat', () => routes.has('a'));
  assert.equal(routes.has('b'), false);
});
