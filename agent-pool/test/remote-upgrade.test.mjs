// WebSocket upgrades through the gateway: the same refusals, and what is relayed.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { connect } from 'node:net';
import { freePort } from './support/cleanup.mjs';
import { openGateway, raw, remoteWorld, upgradeText, WEBSOCKET } from './support/remote-world.mjs';
import { sleep, until } from './support/wait.mjs';

const refusal = line => `HTTP/1.1 ${line}\r\nconnection: close\r\ncontent-length: 0\r\n\r\n`;

async function gateway(t) {
  const world = await remoteWorld(t);
  return { world, port: await openGateway(world) };
}

test('no key, a control route and a proxy that is off are refused', async t => {
  const { world, port } = await gateway(t);
  assert.equal((await raw(port, upgradeText(WEBSOCKET, []))).text, refusal('401 Unauthorized'));
  assert.equal((await raw(port, upgradeText('/teamclaude/x'))).text, refusal('403 Forbidden'));
  assert.equal((await raw(port, upgradeText('/TeamRouter'))).text, refusal('403 Forbidden'));
  world.port = await freePort();
  assert.equal((await raw(port, upgradeText(WEBSOCKET))).text, refusal('503 Service Unavailable'));
  assert.equal(world.proxy.requests.length, 0);
});

test('an accepted upgrade carries bytes both ways, with the headers cleaned', async t => {
  const { world, port } = await gateway(t);
  world.proxy.upgrade = (req, socket) => {
    socket.write('HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\nhello');
    socket.on('data', d => socket.end(`echo ${d}`));
  };
  const socket = connect(port, '127.0.0.1');
  let got = '';
  socket.on('data', d => { got += d; });
  socket.write(upgradeText(WEBSOCKET, ['x-api-key: any', 'cf-ray: r', 'cf-connecting-ip: 203.0.113.9']));
  await until('the greeting', () => got.includes('hello'));
  socket.write('ping');
  await until('the echo', () => got.includes('echo ping'));
  socket.destroy();
  assert.match(got, /^HTTP\/1\.1 101 Switching Protocols\r\nUpgrade: websocket\r\n/);
  const { headers } = world.proxy.requests[0];
  assert.deepEqual([headers['cf-ray'], headers['x-forwarded-for'], headers.host],
    [undefined, '203.0.113.9', `127.0.0.1:${world.proxy.port}`]);
});

test('a refusal of the proxy is relayed, and a proxy that drops it gives 502', async t => {
  const { world, port } = await gateway(t);
  world.proxy.upgrade = (req, socket) => socket.end('HTTP/1.1 401 Unauthorized\r\nConnection: close\r\n\r\n');
  assert.equal((await raw(port, upgradeText(WEBSOCKET))).text, 'HTTP/1.1 401 Unauthorized\r\nConnection: close\r\n\r\n');
  world.proxy.upgrade = (req, socket) => socket.destroy();
  assert.equal((await raw(port, upgradeText(WEBSOCKET))).text, refusal('502 Bad Gateway'));
});

// The body arrives unpacked while the header still says it is in pieces, so a client cannot read it.
test('a refusal sent in pieces is relayed with a header that no longer fits', async t => {
  const { world, port } = await gateway(t);
  world.proxy.upgrade = (req, socket) => socket.end(
    'HTTP/1.1 403 Forbidden\r\ntransfer-encoding: chunked\r\nconnection: close\r\n\r\n2\r\nno\r\n0\r\n\r\n');
  const { text } = await raw(port, upgradeText(WEBSOCKET));
  assert.match(text, /transfer-encoding: chunked/);
  assert(text.endsWith('\r\n\r\nno'), text);
});

test('a device that leaves before the proxy answers leaves the request at the proxy open', async t => {
  const { world, port } = await gateway(t);
  let held, ended = false;
  world.proxy.upgrade = (req, socket) => {
    held = socket;
    socket.on('end', () => { ended = true; });
    socket.on('close', () => { ended = true; });
    socket.resume();
  };
  const socket = connect(port, '127.0.0.1');
  socket.write(upgradeText(WEBSOCKET));
  await until('at the proxy', () => held);
  socket.destroy();
  await sleep(1500);
  assert.equal(ended, false, 'nobody told the proxy');
  held.destroy();
});
