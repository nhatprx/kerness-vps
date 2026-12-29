// Asks the running proxy about itself, over its own HTTP port.

import { request } from 'node:http';
import { createConnection } from 'node:net';
import { demoStatus } from './demo.mjs';
import { DEMO, HOSTED } from './environment.mjs';
import { isOwnPort } from './own-port.mjs';

export function portOpen(port) {
  return new Promise(res => {
    const s = createConnection({ host: '127.0.0.1', port });
    const done = v => {
      s.destroy();
      res(v);
    };
    s.once('connect', () => done(true));
    s.once('error', () => done(false));
    s.setTimeout(800, () => done(false));
  });
}

/**
 * Whether the proxy listens there. Asked before anything sends it a key or a request.
 * VPS Control: on a server it has to be our own, and not somebody who took the port.
 */
export const proxyUp = async port => !!port && (HOSTED ? isOwnPort(port) : portOpen(port));

/** One of the proxy's own JSON answers. Null when there is none. */
export function askProxy(cfg, path) {
  return new Promise(res => {
    const { port, apiKey } = cfg.proxy;
    const req = request({ host: '127.0.0.1', port, path, headers: { 'x-api-key': apiKey }, timeout: 4000 }, r => {
      let b = '';
      r.on('data', d => { b += d; });
      r.on('end', () => {
        try { res(JSON.parse(b)); } catch { res(null); }
      });
      r.on('close', () => res(null));     // broken off: there is no end then
    });
    req.on('timeout', () => req.destroy());
    req.on('error', () => res(null));
    req.end();
  });
}

/** The same, but only when the proxy is there. */
export async function askIfUp(cfg, path) {
  return await proxyUp(cfg?.proxy?.port) ? askProxy(cfg, path) : null;
}

export const proxyStatus = cfg => askIfUp(cfg, '/teamclaude/status');

/** The status, or the simulated one in demo mode. */
export const liveStatus = async cfg => (DEMO ? demoStatus(cfg) : proxyStatus(cfg));
