// Asks the running proxy about itself, over its own HTTP port.

import { request } from 'node:http';
import { createConnection } from 'node:net';
import { demoStatus } from './demo.mjs';
import { DEMO } from './environment.mjs';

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

/** The same, but only when something listens on the port. */
export async function askIfUp(cfg, path) {
  const port = cfg?.proxy?.port;
  return port && await portOpen(port) ? askProxy(cfg, path) : null;
}

export const proxyStatus = cfg => askIfUp(cfg, '/teamclaude/status');

/** The status, or the simulated one in demo mode. */
export const liveStatus = async cfg => (DEMO ? demoStatus(cfg) : proxyStatus(cfg));
