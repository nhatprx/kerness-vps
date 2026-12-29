// The gateway when something is wrong: the proxy off, a request or an answer that breaks off, and remote access
// turned off.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { connect } from 'node:net';
import { freePort } from './support/cleanup.mjs';
import { ask, DEVICE_KEY, openGateway, raw, remoteWorld } from './support/remote-world.mjs';
import { sleep, until } from './support/wait.mjs';

const OFF = 'Agent Pool: the proxy on the host machine is off.';
const UNREACHABLE = 'Agent Pool: the proxy on the host machine cannot be reached.';
const nothingInternal = (world, text) => {
  assert(!text.includes('127.0.0.1') && !text.includes(String(world.proxy.port)), `an internal address: ${text}`);
  assert(!text.includes(DEVICE_KEY) && !text.includes(world.home), `a key or a folder: ${text}`);
};

test('a proxy that is off, or has no port, gives 503 with nothing internal in it', async t => {
  const world = await remoteWorld(t);
  const port = await openGateway(world);
  for (const off of [await freePort(), null, 0]) {
    world.port = off;
    const answer = await ask(port);
    assert.equal(answer.status, 503);
    assert.equal(JSON.parse(answer.text).error.message, OFF);
    assert.equal(answer.headers['retry-after'], undefined);
    nothingInternal(world, answer.text);
  }
});

test('a proxy that drops the request gives 502', async t => {
  const world = await remoteWorld(t);
  const port = await openGateway(world);
  world.proxy.answer = req => req.socket.destroy();
  const answer = await ask(port);
  assert.equal(answer.status, 502);
  assert.deepEqual(JSON.parse(answer.text).error, { type: 'api_error', message: UNREACHABLE });
  nothingInternal(world, answer.text);
});

// The device gets a fixed sentence, and the log of remote access what happened. The tap is asked between the check and the request, so the
// proxy can be taken away exactly there.
test('a proxy that goes away just then gives 502 without its internal address', async t => {
  let world;
  const readConfig = async () => {
    await new Promise(r => world.proxy.server.close(r));
    return world.config();
  };
  world = await remoteWorld(t, { tap: { open: () => null }, readConfig });
  const answer = await ask(await openGateway(world));
  assert.equal(answer.status, 502);
  assert.equal(JSON.parse(answer.text).error.message, UNREACHABLE);
  nothingInternal(world, answer.text);
  assert.match((await world.remote.view()).log, new RegExp(`connect ECONNREFUSED 127\\.0\\.0\\.1:${world.proxy.port}`));
});

test('a device that breaks off ends the request at the proxy', async t => {
  const world = await remoteWorld(t);
  const port = await openGateway(world);
  world.proxy.answer = () => {};
  for (const [length, sent] of [[100, 'only a part'], [2, 'ok']]) {
    const socket = connect(port, '127.0.0.1');
    const before = world.proxy.requests.length;
    socket.write(`POST /v1/messages HTTP/1.1\r\nhost: h\r\nx-api-key: k\r\ncontent-length: ${length}\r\n\r\n${sent}`);
    await until('at the proxy', () => world.proxy.requests[before]?.body === sent);
    socket.destroy();
    await until('ended at the proxy', () => world.proxy.requests[before].broken);
  }
});

// Nothing ends the answer then: the device is left waiting with a part of it.
test('an answer that the proxy breaks off is left open towards the device', async t => {
  const world = await remoteWorld(t);
  const port = await openGateway(world);
  world.proxy.answer = (req, res) => {
    res.writeHead(200, { 'content-type': 'text/event-stream' });
    res.write('data: half\n\n', () => setTimeout(() => res.socket.destroy(), 50));
  };
  const got = await raw(port, `POST /v1/messages HTTP/1.1\r\nhost: h\r\nx-api-key: k\r\ncontent-length: 0\r\n\r\n`, { ms: 2000 });
  assert.match(got.text, /data: half/);
  assert.equal(got.closed, false, 'still open after two seconds');
});

test('a request that is not HTTP is dropped, and the gateway goes on', async t => {
  const world = await remoteWorld(t);
  const port = await openGateway(world);
  assert.deepEqual(await raw(port, 'not http at all\r\n\r\n'), { text: '', closed: true });
  assert.deepEqual(await raw(port, `GET /a b HTTP/1.1\r\nx-api-key: ${DEVICE_KEY}\r\n\r\n`), { text: '', closed: true });
  assert.equal((await ask(port)).status, 200);
});

test('turning remote access off stops the tunnel but the gateway still serves; close ends it', async t => {
  const world = await remoteWorld(t);
  const port = await openGateway(world);
  await until('connected', () => world.remote.summary().connected);
  await world.remote.enable(false);
  await until('stopped', () => !world.remote.summary().running);
  assert.equal((await ask(port)).status, 200, 'still listening on this computer');
  world.remote.close();
  await sleep(100);
  await assert.rejects(ask(port), /ECONNREFUSED|ECONNRESET/);
});
