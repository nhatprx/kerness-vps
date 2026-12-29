// VPS Control: running on a server (AP_HOSTED=1), for the devices of one person. The page and the way in for devices are
// socket files instead of ports, every caller of the proxy needs a key, the proxy keeps running, and what concerns
// the computer in front of the user is switched off.

import { chmod, rm } from 'node:fs/promises';
import { once } from 'node:events';
import { HOSTED } from './environment.mjs';
import { CLOSING, isEnding } from './shutdown.mjs';

// Every route is on one of these two lists; test/hosted-routes.test.mjs fails for one that is not. N is a number.
export const ALLOWED = new Set([
  'GET /api/overview', 'POST /api/proxy/start', 'POST /api/proxy/stop', 'GET /api/proxy/stream',
  'POST /api/run', 'POST /api/capture', 'GET /api/jobs/N/stream', 'POST /api/jobs/N/stdin', 'POST /api/jobs/N/kill',
  'POST /api/accounts/order', 'POST /api/accounts/auto-order', 'POST /api/stop-rule', 'GET /api/rules', 'POST /api/rules',
  'GET /api/remote', 'POST /api/remote/address', 'POST /api/remote/device-add', 'POST /api/remote/device-remove',
  'GET /api/telegram', 'POST /api/telegram/connect', 'POST /api/telegram/disconnect', 'POST /api/telegram/follow',
  'POST /api/telegram/options', 'POST /api/telegram/test',
]);
export const SWITCHED_OFF = new Set([
  'POST /api/awake',                                                     // a server does not sleep
  'GET /api/ide', 'GET /api/ide/switching', 'POST /api/ide/connect', 'POST /api/ide/disconnect',     // editors are on other computers
  'GET /api/claude-app', 'POST /api/claude-app/connect', 'POST /api/claude-app/disconnect',
  // The tunnel to Cloudflare belongs to the dashboard of the VPS.
  'POST /api/remote/install', 'POST /api/remote/login', 'POST /api/remote/setup', 'POST /api/remote/remove', 'POST /api/remote/cancel',
  'POST /api/remote/signout', 'POST /api/remote/enable', 'POST /api/remote/disable',
]);
/** Only what is known to make sense here: a new route of the original stays closed until somebody has looked at it. */
export const isAllowed = (method, path) => !HOSTED || ALLOWED.has(`${method} ${path.replace(/\/\d+(?=\/|$)/g, '/N')}`);

/** Has a server listen on a socket file that at no moment is open to more than `mode` says. */
export async function listenOn(server, path, mode) {
  await rm(path, { force: true });             // left behind by a run that was killed
  const before = process.umask(0o177);
  try { server.listen(path); } finally { process.umask(before); }
  await once(server, 'listening');             // throws when it cannot
  await chmod(path, mode);
}

const LOOK_MS = 1000, FIRST_MS = 1000, LONGEST_MS = 60_000, STEADY_MS = 60_000;

/**
 * Keeps the proxy running while there is an account, also after a restart or a crash, unless the owner has turned it off.
 * @param proxy createProxyProcess() @param settings createAppSettings() @param hasAccounts async () => boolean
 * @returns start and stop as the owner means them: both are remembered
 */
export function createKeeper({ proxy, settings, hasAccounts }) {
  let pause = FIRST_MS, next = 0, upSince = null, timer = null;
  const now = () => performance.now();

  async function look() {
    if (proxy.running) {
      upSince ??= now();
      if (now() - upSince > STEADY_MS) pause = FIRST_MS;
      next = now() + pause;                    // for when it ends
      return;
    }
    upSince = null;
    if (settings.current.proxyOff || now() < next || !await hasAccounts() || settings.current.proxyOff) return;
    // One that cannot run is tried less and less often.
    pause = Math.min(pause * 2, LONGEST_MS);
    next = now() + pause;
    const why = await proxy.start();
    if (why) console.error(`The proxy was not started: ${why}`);
    else if (settings.current.proxyOff) proxy.stop();          // turned off meanwhile
  }
  async function round() {
    try { await look(); } catch (e) { console.error(`Looking after the proxy: ${e.message}`); }
    if (!isEnding()) timer = setTimeout(round, LOOK_MS);
  }

  return {
    begin: () => void round(),
    end: () => clearTimeout(timer),
    async start() {
      await settings.save({ proxyOff: false });
      if (!await hasAccounts()) return 'Add an account first. The proxy then starts by itself.';
      pause = FIRST_MS;
      return proxy.start();
    },
    async stop() {
      if (isEnding()) return CLOSING;
      await settings.save({ proxyOff: true });
      return proxy.running ? proxy.stop() : null;               // one that crashed is not started again
    },
  };
}

const isCodexSignIn = args => args[0] === 'login' && args.includes('--codex');
/**
 * Why this command cannot run now, or null. OpenAI sends every sign-in to the same port of this computer, so there
 * is one at a time. One that was cancelled a moment ago gets the time to end.
 */
export async function refusedNow(args, jobs) {
  if (!HOSTED || !isCodexSignIn(args)) return null;
  for (const job of jobs.running()) {
    if (!isCodexSignIn(job.args)) continue;
    if (job.child.killed) await Promise.race([once(job.child, 'close'), new Promise(r => { setTimeout(r, 3000); })]);
    if (job.running) return 'Another Codex sign-in is open. Finish or cancel it first. It ends by itself after 5 minutes.';
  }
  return null;
}
