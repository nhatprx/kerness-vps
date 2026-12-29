// API: remote access (Cloudflare Tunnel) and the devices allowed through it.

import { HOSTED } from '../environment.mjs';
import { readBody, send } from '../http-io.mjs';

const EARLY_MS = 200;

// Long steps (download, browser sign-in, tunnel creation) run in the background; the page polls /api/remote.
// An error within the first moment (busy, bad host name) is answered directly.
async function inBackground(res, start) {
  const run = start();
  run.catch(() => {});
  const early = await Promise.race([run.then(() => null, e => e), new Promise(r => setTimeout(() => r(null), EARLY_MS))]);
  return early ? send(res, 409, { error: early.message }) : send(res, 202, { ok: true });
}

export function remoteRoutes({ remote }) {
  const background = {
    install: () => remote.install(),
    login: () => remote.login(),
    setup: body => remote.setup(body.hostname),
    remove: () => remote.removeTunnel(),
  };
  // Answered when they are done, with what they return or { ok: true }.
  const direct = {
    cancel: () => void remote.cancel(),
    signout: async () => void await remote.signOut(),
    enable: async () => void await remote.enable(true),
    disable: async () => void await remote.enable(false),
    ...(HOSTED && { address: async body => void await remote.setAddress(body.hostname) }),      // VPS Control
    'device-add': body => remote.addDevice(body),
    'device-remove': async body => void await remote.removeDevice(body.name),
  };
  const actions = [...Object.keys(background), ...Object.keys(direct)].join('|');

  return [
    ['GET', '/api/remote', async ({ res }) => send(res, 200, await remote.view())],
    ['POST', new RegExp(`^/api/remote/(${actions})$`), async ({ req, res, match }) => {
      const body = await readBody(req), action = match[1];
      try {
        if (background[action]) return await inBackground(res, () => background[action](body));
        send(res, 200, await direct[action](body) ?? { ok: true });
      } catch (e) { send(res, 409, { error: e.message }); }
    }],
  ];
}
