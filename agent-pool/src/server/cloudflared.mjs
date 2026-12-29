// The cloudflared program: finding it, installing it, and running it with a home folder of its own.

import { spawn, spawnSync } from 'node:child_process';
import { writeFile, mkdir, rm, chmod, rename } from 'node:fs/promises';
import { existsSync } from 'node:fs';
import { join, delimiter } from 'node:path';
import { runCloudflared } from './cloudflared-command.mjs';

const WIN = process.platform === 'win32';

function asset() {
  const arch = process.arch === 'arm64' ? 'arm64' : 'amd64';
  if (process.platform === 'darwin') return { file: `cloudflared-darwin-${arch}.tgz`, tgz: true };
  if (process.platform === 'linux') return { file: `cloudflared-linux-${arch}` };
  if (WIN) return { file: 'cloudflared-windows-amd64.exe' };
  return null;
}

/** @param state see remote-state.mjs */
export function createCloudflared({ paths: { DIR, HOME, BIN }, live, log }) {
  // Our own copy first; then one the user installed (the desktop app's PATH misses Homebrew's folders).
  function binary() {
    if (existsSync(BIN)) return BIN;
    const dirs = (process.env.PATH || '').split(delimiter);
    if (!WIN) dirs.push('/opt/homebrew/bin', '/usr/local/bin');
    for (const d of dirs) {
      const f = join(d, WIN ? 'cloudflared.exe' : 'cloudflared');
      if (d && existsSync(f)) return f;
    }
    return null;
  }

  function env() {
    // netdns=cgo: resolve through the OS. cloudflared's own Go resolver sends UDP straight to the router's DNS,
    // which macOS's Local Network privacy can block for an app, so lookups time out (sign-in then cannot
    // fetch its certificate, and the tunnel is slow to connect).
    const vars = { ...process.env, HOME, USERPROFILE: HOME, NO_COLOR: '1', GODEBUG: 'netdns=cgo' };
    delete vars.ELECTRON_RUN_AS_NODE;
    return vars;
  }

  const start = (bin, args) =>
    spawn(bin, args, { cwd: DIR, env: env(), stdio: ['ignore', 'pipe', 'pipe'], windowsHide: true });

  // Runs cloudflared to completion, logging its output. Returns { code, out }; throws when the app is closing.
  function run(args, { onLine, timeoutMs = 120_000 } = {}) {
    return runCloudflared(binary(), args, {
      cwd: DIR, env: env(), timeoutMs,
      onChild: child => { live.op = child; },
      onTimeout: () => log('[agent-pool] timed out, stopping cloudflared'),
      onText(t) {
        log(t.replace(/\n$/, ''));
        if (onLine) t.split('\n').forEach(l => onLine(l));
      },
    });
  }

  async function install() {
    const a = asset();
    if (!a) throw new Error(`No cloudflared build for ${process.platform}/${process.arch}.`);
    await mkdir(DIR, { recursive: true, mode: 0o700 });
    const url = `https://github.com/cloudflare/cloudflared/releases/latest/download/${a.file}`;
    log(`[agent-pool] downloading ${url}`);
    const r = await fetch(url, { redirect: 'follow' });
    if (!r.ok) throw new Error(`Download failed: HTTP ${r.status}`);
    const buf = Buffer.from(await r.arrayBuffer());
    if (buf.length < 1_000_000) throw new Error('Download failed: the file is too small to be cloudflared.');
    const tmp = join(DIR, a.file + '.part');
    await writeFile(tmp, buf, { mode: 0o700 });
    if (a.tgz) {
      const t = spawnSync('tar', ['-xzf', tmp, '-C', DIR, 'cloudflared'], { encoding: 'utf8' });
      await rm(tmp, { force: true });
      if (t.status !== 0) throw new Error(`Could not unpack cloudflared: ${t.stderr || t.error?.message}`);
    } else {
      await rename(tmp, BIN);
    }
    await chmod(BIN, 0o755);
    const v = spawnSync(BIN, ['--version'], { encoding: 'utf8', env: env(), windowsHide: true });
    if (v.status !== 0) {
      await rm(BIN, { force: true });
      throw new Error('The downloaded cloudflared does not run on this machine.');
    }
    log(`[agent-pool] installed ${v.stdout.trim()}`);
  }

  return { binary, start, run, install };
}
