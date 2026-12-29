// Where the programs in the editors find the app, when a file says it rather than a socket of its own
// (editor-door.mjs, used on Windows): the app has to prove it holds the key before anything is obeyed.
//
// This drives the app's side. Node makes a real named pipe on Windows and a socket file elsewhere, and the
// proof is the same either way, so these cases run everywhere. The stranger that holds a real pipe is in
// editor-pipe-windows.test.mjs, which cannot be run anywhere else.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createHmac } from 'node:crypto';
import { readFileSync, statSync } from 'node:fs';
import { connect } from 'node:net';
import { join } from 'node:path';
import { createRoutes } from '../src/server/routes.mjs';
import { throwawayFolder } from './support/cleanup.mjs';
import { until } from './support/wait.mjs';

/** The app, listening, and what it wrote about where it listens. */
async function door(t, dir) {
  const file = join(dir, 'route.json'), routes = createRoutes({ sock: file, before: async () => {} });
  await routes.listen();
  t.after(() => routes.close());
  const said = JSON.parse(readFileSync(file, 'utf8'));
  return { routes, file, ...said };
}

/** One line at a time from a connection, as route-wrapper.mjs reads it. */
function lines(socket) {
  const got = [];
  let buf = '';
  socket.setEncoding('utf8').on('data', d => {
    buf += d;
    const ls = buf.split('\n');
    buf = ls.pop();
    for (const l of ls) {
      try {
        got.push(JSON.parse(l));
      } catch {
        got.push({ unreadable: l });
      }
    }
  });
  socket.on('error', () => {});
  return got;
}

const proofOf = (key, nonce) => createHmac('sha256', key).update(`app ${nonce}`).digest('hex');

test('the app proves it has the key, and never sends the key itself', async t => {
  const { key, path } = await door(t, throwawayFolder());
  const client = connect(path);
  t.after(() => client.destroy());
  const got = lines(client);
  client.write('{"prove":"a-nonce"}\n');
  await until('the proof', () => got.length);
  assert.deepEqual(got[0], { proof: proofOf(key, 'a-nonce') });
  assert.equal(got.length, 1, 'nothing else is said to one that has not greeted');
  const everything = JSON.stringify(got);
  assert.ok(!everything.includes(key), 'the key is never on the wire, where anybody may read');
});

test('a chat is known only after the app has proved itself, the way the program in the editor does it', async t => {
  const { routes, key, path } = await door(t, throwawayFolder());
  const client = connect(path);
  t.after(() => client.destroy());
  const got = lines(client);
  client.write('{"prove":"n2"}\n');
  await until('the proof', () => got.length);
  assert.equal(got[0].proof, proofOf(key, 'n2'), 'what the program checks before it greets');
  assert.equal(routes.has('chat-1'), false, 'nothing was greeted yet');
  client.write('{"hello":1,"session":"chat-1"}\n');
  await until('the chat', () => routes.has('chat-1'));
});

test('a nonce longer than the hundred characters that are answered still gets a proof of its own', async t => {
  const { key, path } = await door(t, throwawayFolder());
  const client = connect(path);
  t.after(() => client.destroy());
  const got = lines(client);
  const nonce = 'z'.repeat(250);
  client.write(`{"prove":"${nonce}"}\n`);
  await until('the proof', () => got.length);
  // Only the first hundred characters are answered for. A program of ours sends a UUID, which is shorter.
  assert.equal(got[0].proof, proofOf(key, nonce.slice(0, 100)));
  assert.notEqual(got[0].proof, proofOf(key, nonce), 'the whole of it is not what was answered');
});

test('each start of the app has a key of its own, so an old one is worth nothing', async t => {
  const dir = throwawayFolder();
  const first = await door(t, dir);
  first.routes.close();
  const second = await door(t, dir);
  assert.notEqual(second.key, first.key, 'a new key');
  assert.notEqual(proofOf(second.key, 'n'), proofOf(first.key, 'n'), 'the old key proves nothing now');
  // Where the app listens is another matter, and the two platforms differ there on purpose. A socket file is
  // made afresh under a name of our own, at a fixed place beside the file (editor-door.mjs: route.sock), and
  // nobody else can take that name while the app is off. A pipe name is free for anybody to claim, so Windows
  // picks a new one every start and the file says which it is: an old name is then worth nothing either.
  if (process.platform === 'win32') assert.notEqual(second.path, first.path, 'a new pipe name on Windows');
  else assert.equal(second.path, join(dir, 'route.sock'), 'the same socket beside the file elsewhere');
});

test('only this user may read what the file says', { skip: process.platform === 'win32' && 'no file modes there' },
  async t => {
    const { file } = await door(t, throwawayFolder());
    assert.equal(statSync(file).mode & 0o777, 0o600);
  });
