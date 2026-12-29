// The real proxy of the engine behind the real gateway, with made-up accounts. Whatever host it calls, one receiver on
// this computer gets the request and keeps it.
import { spawn } from 'node:child_process';
import { createServer } from 'node:http';
import { existsSync, readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { pathToFileURL } from 'node:url';
import { freePort, listen, stop, track } from './cleanup.mjs';
import { ask, DEVICE_KEY, ENGINE, openGateway, remoteWorld } from './remote-world.mjs';
import { until } from './wait.mjs';

export const UPSTREAM = 'upstream.example.com';
export const CODEX_UPSTREAM = 'codex.example.com';
export const ACCOUNT_KEY = 'made-up-account';
const PRELOAD = pathToFileURL(join(ENGINE, '..', 'test', 'support', 'one-receiver.mjs')).href;

function writeConfig(world, port, more) {
  const config = world.config();
  const signedIn = { type: 'oauth', accessToken: ACCOUNT_KEY, refreshToken: 'made-up', expiresAt: Date.now() + 86_400_000 };
  Object.assign(config, { upstream: `http://${UPSTREAM}`, autoUpdate: false, accounts: [
    { name: 'A', type: 'apikey', apiKey: ACCOUNT_KEY },
    { ...signedIn, name: 'C', provider: 'codex', upstream: `http://${CODEX_UPSTREAM}` },
  ] }, more);
  config.proxy.port = port;
  writeFileSync(world.configFile, JSON.stringify(config));
}

async function receiver(t) {
  const got = [], upstream = {};
  upstream.answer = (req, res) => res.writeHead(200, { 'content-type': 'application/json' }).end('{"from":"upstream"}');
  upstream.upgrade = (req, socket) => socket.end('HTTP/1.1 101 Switching Protocols\r\nupgrade: websocket\r\nconnection: Upgrade\r\n\r\n');
  const server = createServer((req, res) => {
    got.push({ host: req.headers.host, url: req.url, headers: req.headers });
    upstream.answer(req, res);
  });
  server.on('upgrade', (req, socket) => {
    got.push({ host: req.headers.host, url: req.url, headers: req.headers });
    upstream.upgrade(req, socket);
  });
  const { port, close } = await listen(server);
  t.after(close);
  return { got, port, upstream };
}

/**
 * `got` is what arrived anywhere, `hosts()` every host the proxy connected to, `port` the proxy, `gateway` the gateway.
 * `upstream.answer` and `upstream.upgrade` can be replaced to answer in any other way.
 * @param answer the first `upstream.answer` @param config more of the engine's config @param own more of its environment
 */
export async function engineWorld(t, { answer, config, own } = {}) {
  const { got, port: receiverPort, upstream } = await receiver(t);
  if (answer) upstream.answer = answer;
  const world = await remoteWorld(t);
  const port = await freePort(), log = join(world.data, 'hosts');
  writeConfig(world, port, config);
  const env = {
    ...process.env, TEAMCLAUDE_CONFIG: world.configFile, TEAMCLAUDE_DISABLE_AUTOUPDATE: '1', NO_COLOR: '1',
    HOSTS_LOG: log, RECEIVER_PORT: String(receiverPort), ...own,
  };
  const child = track(spawn(process.execPath, ['--import', PRELOAD, join(ENGINE, 'src', 'index.js'), 'server', '--headless'],
    { cwd: world.data, env, stdio: 'ignore' }));
  t.after(() => stop(child));
  await until('the proxy', () => ask(port, { path: '/teamclaude/x', key: DEVICE_KEY }).catch(() => null), 30_000);
  world.port = port;
  const hosts = () => (existsSync(log) ? [...new Set(readFileSync(log, 'utf8').trim().split('\n'))] : []);
  return { got, upstream, hosts, port, gateway: await openGateway(world) };
}
