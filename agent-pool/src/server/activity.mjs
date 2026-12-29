// Requests per minute over the last hour, for the Activity chart.
//
// The proxy only reports running totals per account, so this keeps the previous totals and adds up
// the differences. It lives in memory: history starts when the server does.

export const MINUTES = 60;
const MIN = 60_000;

export function createActivity() {
  const counts = new Map();   // minute number -> requests seen in it
  let prev = null;            // account name -> last total; null = no baseline yet

  return {
    /** Feed one proxy status. A null status (proxy off) drops the baseline and leaves a gap. */
    record(status, now = Date.now()) {
      if (!status) { prev = null; return; }
      const totals = new Map((status.accounts || []).map(a => [a.name, a.usage?.totalRequests || 0]));
      let n = 0;
      if (prev) {
        for (const [name, total] of totals) {
          if (!prev.has(name)) continue;                       // new or renamed: baseline only
          const d = total - prev.get(name);
          n += d >= 0 ? d : total;                             // the proxy restarted its counters
        }
      }
      prev = totals;
      const m = Math.floor(now / MIN);
      counts.set(m, (counts.get(m) || 0) + n);
      for (const k of counts.keys()) if (k < m - MINUTES) counts.delete(k);
    },
    /** The last 60 complete minutes, oldest first; null where nothing was recorded. */
    view(now = Date.now()) {
      const m = Math.floor(now / MIN);
      return { start: (m - MINUTES) * MIN, perMinute: Array.from({ length: MINUTES }, (_, i) => counts.get(m - MINUTES + i) ?? null) };
    },
  };
}

/** Simulated activity for demo mode: a slow wave with some noise, the same for a given minute. */
export function demoActivity(now = Date.now()) {
  const m = Math.floor(now / MIN);
  const noise = k => {
    const x = Math.sin(k * 127.1) * 43758.5453;
    return x - Math.floor(x);
  };
  return {
    start: (m - MINUTES) * MIN,
    perMinute: Array.from({ length: MINUTES }, (_, i) => {
      const k = m - MINUTES + i;
      return Math.max(0, Math.round(26 + 15 * Math.sin(k / 8) + 7 * Math.sin(k / 3.1) + (noise(k) - 0.5) * 12));
    }),
  };
}
