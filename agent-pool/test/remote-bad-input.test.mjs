// Requests to the gateway, and answers of the proxy, that Node or the tap throw on: one of them must not end the app.
// The gateway runs in this process, so an error that nothing catches fails the test by itself.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createTap } from '../src/server/tap.mjs';
import { ask, DEVICE_KEY, openGateway, raw, remoteWorld, upgradeText, WEBSOCKET } from './support/remote-world.mjs';

const text = (method, headers = []) =>
  [`${method} ${method === 'GET' ? '/v1/models' : '/v1/messages'} HTTP/1.1`, 'host: h', `x-api-key: ${DEVICE_KEY}`, 'connection: close', ...headers, '', ''].join('\r\n');

async function gateway(t, options) {
  const world = await remoteWorld(t, options);
  const port = await openGateway(world);
  const goesOn = async () => {
    world.proxy.answer = (req, res) => res.end('answered');
    assert.equal((await ask(port)).text, 'answered');
  };
  return { world, port, goesOn };
}

test('a request that announces trailers is passed on without the announcement', async t => {
  const { world, port, goesOn } = await gateway(t);
  for (const method of ['GET', 'POST']) {
    const got = await raw(port, text(method, ['trailer: x', 'content-length: 0']));
    assert.match(got.text, /^HTTP\/1\.1 200 /, method);
    assert.equal(world.proxy.requests.at(-1).headers.trailer, undefined);
  }
  assert.match((await raw(port, upgradeText(WEBSOCKET, ['x-api-key: k', 'trailer: x']))).text, /^HTTP\/1\.1 400 /);
  await goesOn();
});

test('an answer that announces trailers arrives, and one with an impossible status gives 502', async t => {
  const { world, port, goesOn } = await gateway(t);
  const answer = head => { world.proxy.answer = (req, res) => res.socket.end(`HTTP/1.1 ${head}\r\ncontent-length: 2\r\n\r\nok`); };
  answer('200 OK\r\ntrailer: x');
  assert.equal((await ask(port)).text, 'ok');
  answer('099 Odd');
  const odd = await ask(port);
  assert.equal(odd.status, 502);
  assert.equal(JSON.parse(odd.text).error.message, 'Agent Pool: the proxy gave an unreadable answer.');
  await goesOn();
});

test('a port that cannot be one gives 502, for requests and upgrades', async t => {
  const { world, port, goesOn } = await gateway(t);
  const good = world.port;
  for (const bad of [99999, -1, 'abc']) {
    world.port = bad;
    assert.equal((await ask(port)).status, 502, `${bad}`);
    assert.match((await raw(port, upgradeText(WEBSOCKET))).text, /^HTTP\/1\.1 502 /, `${bad}`);
  }
  world.port = good;
  await goesOn();
});

test('events in a shape the tap does not know reach the device, and later answers are still read', async t => {
  const answers = [];
  const { world, port, goesOn } = await gateway(t, { tap: createTap({ wanted: () => true, onAnswer: (chat, a) => answers.push(a.text) }) });
  const message = { type: 'message', content: [{ type: 'output_text', text: 'the answer' }] };
  const good = JSON.stringify({ type: 'response.completed', response: { output: [message] } });
  for (const odd of ['null', '{"type":"response.completed","response":{"output":5}}']) {
    const events = `data: ${odd}\n\ndata: ${good}\n\n`;
    world.proxy.answer = (req, res) => res.writeHead(200, { 'content-type': 'text/event-stream' }).end(events);
    for (const path of ['/v1/messages', '/backend-api/codex/responses']) {
      assert.equal((await ask(port, { path, headers: { 'session-id': 's1' }, body: '{}' })).text, events);
    }
  }
  assert.deepEqual(answers, ['the answer', 'the answer']);
  await goesOn();
});
