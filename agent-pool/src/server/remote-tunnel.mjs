// The Cloudflare tunnel: signing in, creating it with its DNS name, keeping it running, and removing it.

import { mkdir, rm, chmod } from 'node:fs/promises';
import { existsSync } from 'node:fs';
import { randomBytes } from 'node:crypto';
import { join } from 'node:path';
import { isEnding } from './shutdown.mjs';

const HOST_RE = /^(?=.{4,253}$)([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$/;

/** @param state see remote-state.mjs, @param cloudflared see cloudflared.mjs */
export function createTunnel(state, cloudflared) {
  const { live, log, paths: { HOME, CERT, CRED } } = state;

  // Opens a page in the browser, where the user authorizes this computer.
  async function login() {
    if (!cloudflared.binary()) await cloudflared.install();
    if (existsSync(CERT)) return log('[agent-pool] already signed in to Cloudflare');
    await mkdir(join(HOME, '.cloudflared'), { recursive: true, mode: 0o700 });
    live.loginUrl = null;
    log('[agent-pool] waiting for you to authorize in the browser…');
    const r = await cloudflared.run(['tunnel', 'login'], {
      timeoutMs: 10 * 60_000,
      onLine(l) {
        const m = l.match(/https:\/\/dash\.cloudflare\.com\/argotunnel\S*/);
        if (m) live.loginUrl = m[0];
      },
    });
    live.loginUrl = null;
    if (!existsSync(CERT)) throw new Error(r.code === null ? 'Sign-in was cancelled.' : 'Sign-in did not finish. Try again.');
    log('[agent-pool] signed in to Cloudflare');
  }

  async function create(origin) {
    const name = `agent-pool-${randomBytes(3).toString('hex')}`;
    const r = await cloudflared.run(['tunnel', ...origin, 'create', '--credentials-file', CRED, '--output', 'json', name]);
    let info = null;
    try {
      info = JSON.parse(r.out.slice(r.out.indexOf('{'), r.out.lastIndexOf('}') + 1));
    } catch { /* no id in what it said: refused below, and the log has the text */ }
    if (r.code !== 0 || !info?.id) throw new Error('Could not create the tunnel; see the log.');
    await chmod(CRED, 0o600).catch(() => {});
    Object.assign(state.saved, { tunnelId: info.id, tunnelName: name, hostname: null });
    await state.save();
  }

  // Creates the tunnel, unless there is one, and its DNS name.
  async function setup(hostname) {
    hostname = String(hostname || '').trim().toLowerCase().replace(/^https?:\/\//, '').replace(/\/.*$/, '');
    if (!HOST_RE.test(hostname)) throw new Error('Enter a full host name, for example pool.example.com.');
    if (!existsSync(CERT)) throw new Error('Sign in to Cloudflare first.');
    const origin = ['--origincert', CERT];
    if (!state.saved.tunnelId || !existsSync(CRED)) await create(origin);
    const r = await cloudflared.run(['tunnel', ...origin, 'route', 'dns', state.saved.tunnelId, hostname]);
    if (r.code !== 0) {
      if (/already exists/i.test(r.out)) {
        throw new Error(`${hostname} already has a DNS record. Choose another name, or delete that record in Cloudflare first.`);
      }
      throw new Error('Could not add the DNS record; see the log.');
    }
    // cloudflared appends the zone when the name is not inside it; use the name it actually added.
    const added = r.out.match(/(?:Added CNAME|route to your tunnel.*?)\s+([a-z0-9.-]+\.[a-z]{2,63})/i)?.[1] || hostname;
    state.saved.hostname = added.toLowerCase();
    await state.save();
    log(`[agent-pool] ${state.saved.hostname} → tunnel ${state.saved.tunnelName}`);
  }

  function clearRestart() {
    clearTimeout(live.restartTimer);
    live.restartTimer = null;
  }

  function run() {
    clearRestart();
    if (live.tunnel || !state.saved.enabled || isEnding()) return;
    const bin = cloudflared.binary();
    if (!bin || !state.saved.tunnelId || !existsSync(CRED)) {
      live.error = 'The tunnel is not set up.';
      return;
    }
    live.connected = false;
    live.stopping = false;
    const child = cloudflared.start(bin, ['tunnel', '--no-autoupdate', 'run', '--credentials-file', CRED,
      '--url', `http://127.0.0.1:${live.gatewayPort}`, state.saved.tunnelId]);
    live.tunnel = child;
    const take = d => {
      const t = d.toString();
      log(t.replace(/\n$/, ''));
      if (!/Registered tunnel connection/.test(t)) return;
      live.connected = true;
      live.error = null;
    };
    child.stdout.on('data', take);
    child.stderr.on('data', take);
    child.on('error', e => { live.error = e.message; });
    child.on('close', code => {
      live.tunnel = null;
      live.connected = false;
      if (live.stopping || !state.saved.enabled) return;
      live.error = `cloudflared exited (${code}); retrying in 10 seconds.`;
      log(`[agent-pool] ${live.error}`);
      live.restartTimer = setTimeout(run, 10_000);
    });
  }

  function stop() {
    clearRestart();
    live.stopping = true;
    live.connected = false;
    const c = live.tunnel;
    if (!c) return;
    c.kill('SIGTERM');
    setTimeout(() => { if (live.tunnel === c) c.kill('SIGKILL'); }, 5000);
  }

  async function remove() {
    stop();
    const { tunnelId, hostname } = state.saved;
    if (tunnelId && existsSync(CERT)) {
      await new Promise(r => setTimeout(r, 1500));
      await cloudflared.run(['tunnel', '--origincert', CERT, 'cleanup', tunnelId]);
      const r = await cloudflared.run(['tunnel', '--origincert', CERT, 'delete', '-f', tunnelId]);
      if (r.code !== 0) {
        log('[agent-pool] the tunnel could not be deleted in Cloudflare; '
          + 'delete it in the dashboard (Zero Trust → Networks → Tunnels).');
      }
    }
    await rm(CRED, { force: true });
    state.forgetTunnel();
    await state.save();
    if (hostname) log(`[agent-pool] the DNS record for ${hostname} stays in Cloudflare; delete it there if you no longer need it.`);
  }

  async function signOut() {
    if (state.saved.tunnelId) throw new Error('Remove the tunnel first.');
    await rm(CERT, { force: true });
    log('[agent-pool] signed out of Cloudflare on this machine');
  }

  return { login, setup, run, stop, remove, signOut };
}
