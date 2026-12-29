// The gateway: what stands between the tunnel and the proxy.
//
// The proxy admits loopback callers without a key unless the request carries a forwarding header. cloudflared
// connects from 127.0.0.1, so pointing it straight at the proxy would rest the whole pool's safety on Cloudflare
// always adding X-Forwarded-For. The gateway sets that header on every request itself, so the proxy always
// treats tunnel traffic as remote and requires a key; it also refuses keyless requests and the proxy's control
// routes before they reach the proxy.

import { createServer, request as httpRequest } from 'node:http';
import { cleanHeaders, deny, fail, headOf, isPath, passHead, refusedPath, UNREACHABLE } from './gateway-headers.mjs';
import { listenOn } from './hosted.mjs';
import { portOpen } from './proxy-status.mjs';

const toProxy = (req, port) =>
  ({ host: '127.0.0.1', port, method: req.method, path: req.url, headers: cleanHeaders(req.headers, port) });

/**
 * Listens on a free port of this computer only, and resolves to the server.
 * @param socket VPS Control: a file to listen on instead. Then only keys of devices pass, not the pool's own
 */
export async function startGateway({ proxyPort, readConfig, tap, log, socket = null }) {
  /** The name of the device whose key this is. */
  async function deviceOf(req) {
    const key = req.headers['x-api-key'];
    return (await readConfig().catch(() => null))?.proxy?.clientKeys?.find?.(k => k?.key === key)?.name;
  }
  // Lets tap.mjs look on, for a device whose key is ours.
  async function watcher(req) {
    const device = await deviceOf(req);
    return device ? tap.open({ method: req.method, url: req.url, headers: req.headers, device }) : null;
  }

  // A device gets a fixed sentence; what happened, with internal addresses, is for the log on this computer.
  function failed(e, answer) {
    log(`[agent-pool] a request to the proxy failed: ${e.message}`);
    answer();
  }

  /** Why a request or an upgrade does not get in: [status, its name, a sentence for the device], or null. */
  async function refusal(req) {
    if (!req.headers['x-api-key']) return [401, 'Unauthorized', 'Agent Pool: this device has no key (x-api-key).'];
    if (!isPath(req.url)) return [400, 'Bad Request', 'Agent Pool: the address must be a path that starts with "/".'];
    if (refusedPath(req.url)) return [403, 'Forbidden', 'Agent Pool: control routes are only available on the host machine.'];
    if (socket && !await deviceOf(req)) return [401, 'Unauthorized', 'Agent Pool: this key is not known, or was revoked.'];
    const port = await proxyPort();
    if (!port || !(await portOpen(port))) return [503, 'Service Unavailable', 'Agent Pool: the proxy on the host machine is off.'];
    return null;
  }

  async function onRequest(req, res) {
    const refused = await refusal(req);
    if (refused) return deny(res, refused[0], refused[2]);
    const port = await proxyPort();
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

  async function onUpgrade(req, client, first) {
    const refused = await refusal(req);
    if (refused) return fail(client, refused[0], refused[1]);
    const port = await proxyPort();
    const up = httpRequest(toProxy(req, port));
    up.on('upgrade', (r, upSock, upFirst) => {
      client.write(headOf(r));
      if (upFirst?.length) client.write(upFirst);
      if (first?.length) upSock.write(first);
      upSock.on('error', () => client.destroy());
      client.on('error', () => upSock.destroy());
      upSock.pipe(client);
      client.pipe(upSock);
    });
    up.on('response', r => {
      client.write(headOf(r));
      r.pipe(client);
    });
    up.on('error', e => failed(e, () => fail(client, 502, 'Bad Gateway')));
    up.end();
  }

  // Whatever goes wrong with one request must not end the app.
  const gw = createServer((req, res) => onRequest(req, res).catch(e => failed(e, () => deny(res, 502, UNREACHABLE))));
  gw.on('upgrade', (req, client, first) => {
    client.on('error', () => {});
    onUpgrade(req, client, first).catch(e => failed(e, () => fail(client, 502, 'Bad Gateway')));
  });
  gw.on('clientError', (e, client) => client.destroy());
  if (socket) await listenOn(gw, socket, 0o666);        // any program may ask; what counts is the key
  else await new Promise((res, rej) => {
    gw.once('error', rej);
    gw.listen(0, '127.0.0.1', res);
  });
  return gw;
}
