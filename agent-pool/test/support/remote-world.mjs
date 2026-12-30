// Remote access on its own: a throwaway data folder, the stand-in for cloudflared, a proxy that only records what
// reaches it, and the real config writer of the engine working on a made-up config.
import { createServer, request } from 'node:http';
import { connect } from 'node:net';
import { chmodSync, existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { createRemote } from '../../src/server/remote.mjs';
import { listen } from './cleanup.mjs';
import { ownHome } from './own-home.mjs';
import { putStandIn } from './stand-in.mjs';
import { until } from './wait.mjs';
import './no-internet.mjs';

const SUPPORT = dirname(fileURLToPath(import.meta.url));
export const ENGINE = resolve(SUPPORT, '..', '..', 'engine');
export const DEVICE_KEY = 'apd-made-up-device-key';
export const POOL_KEY = 'tc-made-up-pool-key';

export function installFake(dir) {
  const source = readFileSync(join(SUPPORT, 'fake-cloudflared.cjs'), 'utf8');
  if (process.platform === 'win32') {
    writeFileSync(join(dir, 'cloudflared.cjs'), source);      // beside the program: it looks there for behave.json
    return putStandIn(join(dir, 'cloudflared.exe'), join(dir, 'cloudflared.cjs'));
  }
  writeFileSync(join(dir, 'cloudflared'), `#!${process.execPath}\n${source}`);
  chmodSync(join(dir, 'cloudflared'), 0o755);
}

/** A tunnel that is already signed in and set up, as after the three steps in the app. */
export function writeSetUp(dir, state = {}) {
  mkdirSync(join(dir, 'home', '.cloudflared'), { recursive: true });
  writeFileSync(join(dir, 'home', '.cloudflared', 'cert.pem'), 'made up');
  writeFileSync(join(dir, 'tunnel.json'), '{}');
  const saved = { enabled: false, hostname: 'pool.example.com', tunnelId: 'tunnel-0', tunnelName: 'made-up', ...state };
  writeFileSync(join(dir, 'remote.json'), JSON.stringify(saved));
}

// Keeps what arrived; `proxy.answer` can be replaced to answer in any other way.
async function fakeProxy() {
  const proxy = { requests: [], answer: (req, res) => res.writeHead(200, { 'x-from': 'proxy' }).end('answered') };
  const server = createServer((req, res) => {
    const seen = { method: req.method, url: req.url, headers: req.headers, body: '', broken: false };
    proxy.requests.push(seen);
    req.on('data', d => { seen.body += d; });
    req.on('aborted', () => { seen.broken = true; });
    res.on('close', () => { if (!res.writableFinished) seen.broken = true; });
    proxy.answer(req, res, seen);
  });
  server.on('upgrade', (req, socket, head) => {
    proxy.requests.push({ method: req.method, url: req.url, headers: req.headers, upgrade: true });
    socket.on('error', () => {});
    proxy.upgrade(req, socket, head);
  });
  proxy.upgrade = (req, socket) => socket.end('HTTP/1.1 400 Bad Request\r\nconnection: close\r\n\r\n');
  Object.assign(proxy, await listen(server), { server });
  return proxy;
}

function places(port) {
  const { home } = ownHome(), data = join(home, 'data'), dir = join(data, 'remote'), configFile = join(data, 'agent-pool.json');
  mkdirSync(dir, { recursive: true });
  const config = { proxy: { port, apiKey: POOL_KEY, clientKeys: [{ name: 'laptop', key: DEVICE_KEY, scope: 'inference' }] }, accounts: [] };
  writeFileSync(configFile, JSON.stringify(config));
  installFake(dir);
  return { home, data, dir, configFile };
}

/** `options` go to createRemote in place of the defaults. The fake cloudflared is in place and the tunnel set up. */
export async function remoteWorld(t, { setUp = true, state, ...options } = {}) {
  const proxy = await fakeProxy();
  const world = { ...places(proxy.port), proxy, port: proxy.port };
  if (setUp) writeSetUp(world.dir, state);
  world.config = () => JSON.parse(readFileSync(world.configFile, 'utf8'));
  world.make = () => createRemote({
    dataDir: world.data, engineDir: ENGINE, proxyPort: async () => world.port, getStatus: async () => null,
    readConfig: async () => world.config(), childEnv: () => ({ ...process.env, TEAMCLAUDE_CONFIG: world.configFile }),
    ...options,
  });
  world.remote = world.make();
  t.after(() => {
    world.remote.close();
    proxy.close();
  });
  await world.remote.init();
  world.behave = how => writeFileSync(join(world.dir, 'behave.json'), JSON.stringify(how));
  world.calls = () => (existsSync(join(world.dir, 'calls.jsonl'))
    ? readFileSync(join(world.dir, 'calls.jsonl'), 'utf8').trim().split('\n').map(JSON.parse) : []);
  return world;
}

/** Turns remote access on and returns the port of the gateway, as cloudflared was told it. */
export async function openGateway(world) {
  await world.remote.enable(true);
  const file = join(world.dir, 'gateway');
  const url = await until('the gateway', () => existsSync(file) && readFileSync(file, 'utf8'));
  return Number(new URL(url).port);
}

/** A request with the path written exactly as given, which fetch would tidy up first. */
export function ask(port, { path = '/v1/messages', method = 'POST', key = DEVICE_KEY, headers = {}, body } = {}) {
  return new Promise((done, failed) => {
    const all = key === null ? headers : { 'x-api-key': key, ...headers };
    const req = request({ host: '127.0.0.1', port, path, method, headers: all, agent: false, timeout: 8000 }, res => {
      let text = '';
      res.on('data', d => { text += d; });
      res.on('end', () => done({ status: res.statusCode, headers: res.headers, text }));
      res.on('aborted', () => done({ status: res.statusCode, headers: res.headers, text, broken: true }));
    });
    req.on('timeout', () => req.destroy(new Error('no answer')));
    req.on('error', failed);
    req.end(body);
  });
}

/** Sends `text` as it is and returns everything that comes back until the other side closes (or `ms` pass). */
export function raw(port, text, { ms = 8000 } = {}) {
  return new Promise(done => {
    let got = '';
    const socket = connect(port, '127.0.0.1', () => socket.write(text));
    const end = closed => {
      clearTimeout(timer);
      socket.destroy();
      done({ text: got, closed });
    };
    const timer = setTimeout(() => end(false), ms);
    socket.on('data', d => { got += d; });
    socket.on('error', () => end(true));
    socket.on('close', () => end(true));
  });
}

/** The only upgrade that a device may ask for. */
export const WEBSOCKET = '/backend-api/codex/responses';
export const upgradeText = (path, headers = [`x-api-key: ${DEVICE_KEY}`]) =>
  [`GET ${path} HTTP/1.1`, 'host: pool.example.com', 'connection: Upgrade', 'upgrade: websocket', ...headers, '', ''].join('\r\n');
