// What the parts of remote access share: where their files are, the log, how things stand now (`live`), and
// what is kept over restarts (`saved`, in <data>/remote/remote.json).

import { readFile, writeFile, mkdir, rename } from 'node:fs/promises';
import { join } from 'node:path';

const MAX_LOG = 64 * 1024;
const NO_TUNNEL = { enabled: false, hostname: null, tunnelId: null, tunnelName: null };

export function createRemoteState(dataDir) {
  const DIR = join(dataDir, 'remote');
  const HOME = join(DIR, 'home');
  const STATE = join(DIR, 'remote.json');
  const paths = {
    DIR, HOME,
    BIN: join(DIR, process.platform === 'win32' ? 'cloudflared.exe' : 'cloudflared'),
    CERT: join(HOME, '.cloudflared', 'cert.pem'),
    CRED: join(DIR, 'tunnel.json'),
  };
  const live = {
    busy: null, log: '', loginUrl: null, error: null,
    tunnel: null, connected: false, gateway: null, gatewayPort: null, restartTimer: null, stopping: false,
    op: null,
  };

  function log(line) {
    live.log += line.endsWith('\n') ? line : line + '\n';
    if (live.log.length > MAX_LOG) live.log = live.log.slice(-MAX_LOG);
  }

  return {
    paths, live, log,
    saved: { ...NO_TUNNEL },
    forgetTunnel() { this.saved = { ...NO_TUNNEL }; },
    async load() {
      try {
        this.saved = { ...this.saved, ...JSON.parse(await readFile(STATE, 'utf8')) };
      } catch (e) {
        // Not there until a tunnel is set up. Anything else means that a tunnel may be forgotten: say so.
        if (e.code !== 'ENOENT') log(`[agent-pool] the saved remote settings could not be read: ${e.message}`);
      }
    },
    async save() {
      await mkdir(DIR, { recursive: true, mode: 0o700 });
      const tmp = STATE + '.tmp';
      await writeFile(tmp, JSON.stringify(this.saved, null, 2) + '\n', { mode: 0o600 });
      await rename(tmp, STATE);
    },
  };
}
