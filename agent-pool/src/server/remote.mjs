// Remote access: lets the user's other devices use this pool over a Cloudflare Tunnel on their own domain.
//
//   device --https--> Cloudflare --tunnel--> cloudflared (this machine) --> gateway (127.0.0.1:random) --> proxy
//
// Everything Cloudflare-side is done with the cloudflared CLI (tunnel login / create / route dns / run), so no
// Cloudflare API token is needed. cloudflared and its files live in <data>/remote, with HOME pointed there, so
// a cloudflared the user already set up in ~/.cloudflared is never read or changed.
//
// The parts: cloudflared.mjs runs the program, remote-tunnel.mjs the tunnel, remote-gateway.mjs decides what
// gets in, remote-devices.mjs gives out the keys, and remote-state.mjs is what they share.

import { existsSync } from 'node:fs';
import { createCloudflared } from './cloudflared.mjs';
import { createDevices } from './remote-devices.mjs';
import { startGateway } from './remote-gateway.mjs';
import { createRemoteState } from './remote-state.mjs';
import { createTunnel } from './remote-tunnel.mjs';

export function createRemote({ dataDir, engineDir, childEnv, proxyPort, getStatus, readConfig, demo, tap, socket = null }) {
  const state = createRemoteState(dataDir);
  const { live, log, paths: { CERT } } = state;
  const cloudflared = createCloudflared(state);
  const tunnel = createTunnel(state, cloudflared);
  const { editConfig, reloadProxy, addDevice, removeDevice, devices } =
    createDevices({ engineDir, childEnv, proxyPort, getStatus, readConfig, demo });

  // One long step at a time; its error stays on the page.
  async function exclusive(name, fn) {
    if (demo) throw new Error('Demo mode: remote access is disabled.');
    if (live.busy) throw new Error(`Busy: ${live.busy}`);
    live.busy = name;
    live.error = null;
    try {
      return await fn();
    } catch (e) {
      live.error = e.message;
      log(`[agent-pool] ${e.message}`);
      throw e;
    } finally {
      live.busy = null;
    }
  }

  async function ensureGateway() {
    if (live.gateway) return;
    const gateway = await startGateway({ proxyPort, readConfig, tap, log, socket });
    live.gateway = gateway;
    live.gatewayPort = gateway.address().port ?? null;
  }

  async function enable(on) {
    if (demo) throw new Error('Demo mode: remote access is disabled.');
    if (on && (!state.saved.tunnelId || !state.saved.hostname)) throw new Error('Set up the tunnel first.');
    state.saved.enabled = !!on;
    await state.save();
    if (!on) return tunnel.stop();
    await ensureGateway();
    tunnel.run();
  }

  // VPS Control: the way in from outside belongs to the dashboard, which says here what it is called.
  async function setAddress(hostname) {
    if (hostname !== null && (typeof hostname !== 'string' || !/^[a-z0-9.-]{1,253}$/.test(hostname))) {
      throw new Error('Not a host name: small letters, digits, dots and dashes only.');
    }
    state.saved.hostname = hostname;
    await state.save();
  }

  function summary() {
    if (socket) {
      const { hostname } = state.saved;
      return { enabled: !!hostname, hostname, connected: !!hostname, running: false, error: live.error };
    }
    return {
      enabled: !!state.saved.enabled,
      hostname: state.saved.hostname,
      connected: live.connected,
      running: !!live.tunnel,
      error: live.error,
    };
  }

  async function view() {
    const { tunnelId, tunnelName } = state.saved;
    return {
      demo,
      installed: !!cloudflared.binary(),
      signedIn: existsSync(CERT),
      tunnel: tunnelId ? { id: tunnelId, name: tunnelName } : null,
      ...summary(),
      busy: live.busy,
      loginUrl: live.loginUrl,
      log: live.log.split('\n').slice(-80).join('\n'),
      devices: await devices(),
    };
  }

  function cancel() {
    if (live.op) live.op.kill('SIGTERM');
  }

  function close() {
    tunnel.stop();
    cancel();
    live.gateway?.close();
  }

  async function init() {
    await state.load();
    if (socket) return ensureGateway();        // always there, also for devices that come through vps-connect
    if (demo || !state.saved.enabled || !state.saved.tunnelId) return;
    try {
      await ensureGateway();
      tunnel.run();
    } catch (e) {
      live.error = e.message;
    }
  }

  return {
    init, summary, view, close, cancel,
    install: () => exclusive('installing cloudflared', cloudflared.install),
    login: () => exclusive('signing in to Cloudflare', tunnel.login),
    setup: h => exclusive('setting up the tunnel', () => tunnel.setup(h)),
    removeTunnel: () => exclusive('removing the tunnel', tunnel.remove),
    signOut: () => exclusive('signing out', tunnel.signOut),
    enable,
    addDevice, removeDevice, setAddress,
    // Also used by the server for other config edits (account order).
    editConfig, reloadProxy,
  };
}
