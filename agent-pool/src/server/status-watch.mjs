// Looks at the proxy's status on a timer: for quota alerts in Telegram, and for the chart of requests.

import { stoppedProviders } from './account-views.mjs';
import { DEMO } from './environment.mjs';
import { readConfig } from './pool-config.mjs';
import { liveStatus, proxyStatus } from './proxy-status.mjs';
import { createQuotaAlerts } from './quota-alerts.mjs';

const ALERT_MS = Number(process.env.AP_ALERT_MS) || 30_000;
const SAMPLE_MS = 15_000;

export function watchQuota({ telegram, views, settingsView }) {
  const quotaAlerts = createQuotaAlerts();
  setInterval(async () => {
    if (DEMO || !telegram.options.alerts) return void quotaAlerts(null);
    try {
      const cfg = await readConfig(), status = await liveStatus(cfg);
      const threshold = settingsView(cfg).threshold / 100, stopped = stoppedProviders(status);
      const lines = quotaAlerts(status && await views.withLive(status), { threshold, stopped });
      for (const l of lines) telegram.alert(l);
    } catch { /* the next look tries again */ }
  }, ALERT_MS).unref();
}

/** Sampled here too, so the chart has no holes while no window is open. */
export function sampleActivity(activity) {
  setInterval(async () => {
    if (DEMO) return;
    try {
      activity.record(await proxyStatus(await readConfig()));
    } catch { /* the next sample tries again */ }
  }, SAMPLE_MS).unref();
}
