// The engine's settings as the page shows them.

import { attempt } from './engine.mjs';

const routeView = r => ({
  name: r.name,
  match: Array.isArray(r.match) ? r.match : r.match ? [r.match] : [],
  accounts: Array.isArray(r.accounts) && r.accounts.length ? r.accounts.map(String) : null,
});

/** @param engine from loadEngine() */
export function createSettingsView({ distributionMode, resolveExpiryRouting }) {
  return cfg => {
    const distribute = attempt(() => distributionMode(cfg.distributeSessions), 'off');
    const t = Number(cfg.switchThreshold), stop = cfg.stopWhenOut;
    return {
      threshold: Number.isFinite(t) ? Math.round(t * 1000) / 10 : 98,
      distribute: distribute === 'even' ? 'on' : distribute,
      scoring: typeof cfg.adaptiveDistribution?.scoring === 'string' ? cfg.adaptiveDistribution.scoring : '',
      expiry: attempt(() => !!resolveExpiryRouting(cfg.expiryRouting).enabled, false),
      probe: Number(cfg.quotaProbeSeconds) || 0,
      warmup: Number(cfg.warmupSeconds) || 0,
      warmupSchedule: cfg.warmupSchedule || null,
      stop: { mode: stop?.accounts?.length ? (stop.mode === 'any' ? 'any' : 'all') : 'off', accounts: stop?.accounts || [] },
      routes: (Array.isArray(cfg.routes) ? cfg.routes : []).map(routeView),
    };
  };
}
