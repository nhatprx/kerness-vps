// Turns proxy statuses into the few quota events worth a message: nearly out, out, reset, and the pool
// stopping or going on. The first status after a gap only sets the baseline, so starting the app does
// not repeat what was already so.

const NEAR = 0.9, BACK = 0.8, SPENT = 0.98;
const WINDOWS = [['h5', '5-hour'], ['d7', 'Weekly']];

const WHEN = { weekday: 'short', hour: '2-digit', minute: '2-digit', hour12: false };
const at = ms => ms > Date.now() ? ` Resets ${new Date(ms).toLocaleString([], WHEN)}.` : '';

/** Past its reset a window is empty, whatever was last measured. */
export const hasReset = (due, now = Date.now()) => !!due && due <= now;
/** A share as a whole percent, rounded down. The inner rounding undoes that 0.29 * 100 is 28.999… */
export const percent = share => Math.floor(Math.round(share * 1000) / 10);

export function createQuotaAlerts() {
  let prev = null;   // "account|window" -> ok | near | out
  const resets = new Map();   // the same key -> when that window resets
  const shares = new Map();   // the same key -> the share that was measured last

  /** @param accounts the page's account rows, or null while the proxy is off. Returns lines to send. */
  return function check(accounts, { threshold = 0.98, stopped = [] } = {}) {
    if (!accounts) { prev = null; return []; }
    const next = new Map(), lines = [];
    for (const a of accounts) {
      if (a.disabled || a.type === 'apikey') continue;
      for (const [k, name] of WINDOWS) {
        const key = `${a.id ?? a.name}|${k}`, v = a.quota?.[k], was = prev?.get(key), before = shares.get(key);
        const due = a.quota?.[`${k}Reset`] ?? resets.get(key);
        if (due) resets.set(key, due);
        if (v != null) shares.set(key, v);
        // Not measured yet says nothing new.
        let now = hasReset(due) ? 'ok' : v == null ? was ?? 'ok' : v >= threshold ? 'out' : v >= NEAR ? 'near' : 'ok';
        // Hovering around 90% is one event, not several.
        if (now === 'ok' && was === 'near' && v != null && v >= BACK) now = 'near';
        next.set(key, now);
        if (!was || was === now) continue;
        const quota = `**${a.name}**: ${name} quota`;
        // Neither past its reset nor less used than before: only the threshold was raised.
        if (now === 'ok' && !hasReset(due) && v >= before) continue;
        if (now === 'ok') lines.push(`${quota} has reset.`);
        else if (now === 'out' || was === 'ok') {
          const share = `${percent(v)}%`;
          const out = v >= SPENT ? `is used up (${share}).` : `is at ${share}, the limit you set for switching.`;
          lines.push(`${quota} ${now === 'out' ? out : `is at ${share}.`}${at(a.quota[`${k}Reset`])}`);
        }
      }
    }
    for (const p of ['anthropic', 'codex']) {
      const key = `stopped|${p}`, name = p === 'codex' ? 'Codex' : 'Claude', s = stopped.find(x => x.provider === p);
      next.set(key, s ? 'out' : 'ok');
      const was = prev?.get(key);
      if (!was || was === next.get(key)) continue;
      lines.push(s
        ? `${name} requests are stopped. ${s.unusable ? 'Cannot be used (signed out or refused)' : 'Out of quota'}: ${s.accounts.join(', ')}.${at(s.until)}`
        : `${name} requests are served again.`);
    }
    prev = next;
    return lines;
  };
}
