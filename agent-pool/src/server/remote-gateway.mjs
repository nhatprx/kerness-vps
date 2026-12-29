// The gateway: what stands between the tunnel and the proxy.
//
// The proxy admits loopback callers without a key unless the request carries a forwarding header. cloudflared
// connects from 127.0.0.1, so pointing it straight at the proxy would rest the whole pool's safety on Cloudflare
// always adding X-Forwarded-For. The gateway sets that header on every request itself, so the proxy always
// treats tunnel traffic as remote and requires a key; it also refuses keyless requests and the proxy's control
// routes before they reach the proxy.

import { createServer, request as httpRequest } from 'node:http';
import { cleanHeaders, deny, fail, headOf, isPath, passHead, refusedPath, UNREACHABLE } from './gateway-headers.mjs';
import { portOpen } from './proxy-status.mjs';

const toProxy = (req, port) =>
  ({ host: '127.0.0.1', port, method: req.method, path: req.url, headers: cleanHeaders(req.headers, port) });

/** Listens on a free port of this computer only, and resolves to the server. */
export async function startGateway({ proxyPort, readConfig, tap, log }) {
  // Lets tap.mjs look on, for a device whose key is ours.
  async function watcher(req) {
    const key = req.headers['x-api-key'];
    const device = (await readConfig().catch(() => null))?.proxy?.clientKeys?.find?.(k => k?.key === key)?.name;
    return device ? tap.open({ method: req.method, url: req.url, headers: req.headers, device }) : null;
  }

  // A device gets a fixed sentence; what happened, with internal addresses, is for the log on this computer.
  function failed(e, answer) {
    log(`[agent-pool] a request to the proxy failed: ${e.message}`);
    answer();
  }

  async function onRequest(req, res) {
    if (!req.headers['x-api-key']) return deny(res, 401, 'Agent Pool: this device has no key (x-api-key).');
    if (!isPath(req.url)) return deny(res, 400, 'Agent Pool: the address must be a path that starts with "/".');
    if (refusedPath(req.url)) return deny(res, 403, 'Agent Pool: control routes are only available on the host machine.');
    const port = await proxyPort();
    if (!port || !(await portOpen(port))) return deny(res, 503, 'Agent Pool: the proxy on the host machine is off.');
    const watch = tap ? await watcher(req) : null;
    const up = httpRequest(toProxy(req, port), r => {
      const unreadable = passHead(r, res);
      if (unreadable) return up.destroy(unreadable);
      if (watch) {
        watch.response(r.statusCode, r.headers);
        r.on('data', watch.data);
        r.on('end', watch.end);
      }
      r.pipe(res);
    });
    // A device that left has ended the request to the proxy itself.
    up.on('error', e => res.destroyed || failed(e, () => deny(res, 502, e.sentence || UNREACHABLE)));
    res.on('close', () => { if (!res.writableFinished) up.destroy(); });
    if (watch) req.on('data', watch.body);
    req.pipe(up);
  }

  async function onUpgrade(req, socket, first) {
    if (!req.headers['x-api-key']) return fail(socket, 401, 'Unauthorized');
    if (!isPath(req.url)) return fail(socket, 400, 'Bad Request');
    if (refusedPath(req.url)) return fail(socket, 403, 'Forbidden');
    const port = await proxyPort();
    if (!port || !(await portOpen(port))) return fail(socket, 503, 'Service Unavailable');
    const up = httpRequest(toProxy(req, port));
    up.on('upgrade', (r, upSock, upFirst) => {
      socket.write(headOf(r));
      if (upFirst?.length) socket.write(upFirst);
      if (first?.length) upSock.write(first);
      upSock.on('error', () => socket.destroy());
      socket.on('error', () => upSock.destroy());
      upSock.pipe(socket);
      socket.pipe(upSock);
    });
    up.on('response', r => {
      socket.write(headOf(r));
      r.pipe(socket);
    });
    up.on('error', e => failed(e, () => fail(socket, 502, 'Bad Gateway')));
    up.end();
  }

  // Whatever goes wrong with one request must not end the app.
  const gw = createServer((req, res) => onRequest(req, res).catch(e => failed(e, () => deny(res, 502, UNREACHABLE))));
  gw.on('upgrade', (req, socket, first) => {
    socket.on('error', () => {});
    onUpgrade(req, socket, first).catch(e => failed(e, () => fail(socket, 502, 'Bad Gateway')));
  });
  gw.on('clientError', (e, socket) => socket.destroy());
  await new Promise((res, rej) => {
    gw.once('error', rej);
    gw.listen(0, '127.0.0.1', res);
  });
  return gw;
}
