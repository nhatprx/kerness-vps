// Everything the page shows at a glance: the answer of /api/overview.

import { currentNames, stoppedProviders } from './account-views.mjs';
import { demoActivity } from './activity.mjs';
import { demoStatus } from './demo.mjs';
import { CONFIG_PATH, DEMO, ENTRY } from './environment.mjs';
import { readConfig } from './pool-config.mjs';
import { askProxy, portOpen } from './proxy-status.mjs';
import { runLine } from './run-line.mjs';

/** Whether something listens on the proxy's port, and what it says. */
async function look(cfg, port) {
  if (DEMO) return { up: true, status: demoStatus(cfg) };
  const up = port ? await portOpen(port) : false;
  return { up, status: up ? await askProxy(cfg, '/teamclaude/status') : null };
}

/** Which accounts had their 5-hour window started early, and why it did not work. */
const warmView = warm => (warm ? {
  nextRunAt: warm.nextRunAt ?? null,
  accounts: (warm.accounts || []).map(({ id, name, status, error, restsUntil, weekSpent }) => (
    { id: id ?? null, name, status, error, restsUntil: restsUntil ?? null, weekSpent: !!weekSpent })),
} : null);

export function createOverview({ proxy, settings, settingsView, views, awake, remote, activity }) {
  return async () => {
    const cfg = await readConfig();
    const port = cfg?.proxy?.port ?? null;
    const { up, status } = await look(cfg, port);
    return {
      demo: DEMO,
      configPath: CONFIG_PATH,
      cliEntry: ENTRY,
      runLine: runLine(),
      platform: process.platform,
      desktop: !!process.env.AP_DESKTOP,
      port,
      up,
      managed: proxy.running,
      pid: proxy.pid,
      startedAt: proxy.startedAt,
      settings: cfg ? settingsView(cfg) : null,
      accounts: await views.withLive(status),
      current: status?.currentAccount ?? null,
      currents: currentNames(status),
      stopped: stoppedProviders(status).map(v => ({ provider: v.provider, accounts: v.accounts, until: v.until, unusable: !!v.unusable })),
      autoOrder: settings.current.autoOrder,
      awake: { wanted: settings.current.keepAwake, active: awake.active, supported: awake.supported },
      sessions: status?.sessions ? { active: status.sessions.active ?? null, known: status.sessions.known ?? null } : null,
      remote: remote.summary(),
      warm: warmView(status?.warm),
      activity: DEMO ? demoActivity() : activity.view(),
    };
  };
}
