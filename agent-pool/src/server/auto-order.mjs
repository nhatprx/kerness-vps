// Automatic account order: quota that is about to expire unused goes first.
//
// Last call: a window that resets within LAST_CALL with quota left up to the stop rule (`threshold`) goes
// before everything else, the earliest reset first. After it is used up or has reset, the next one follows.
//
// Everything else goes by urgency. For each window, urgency = share of quota left / share of the window's
// time left, on a log scale: 0 is on pace, 1 is twice the quota the time left calls for. The weekly window
// decides; the 5-hour one adds up to about two points when it is about to reset unused, and never counts
// against an account: a nearly full 5-hour window only means its turn is short. Unknown or unstarted
// windows are on pace. Left is counted up to 100 % here: up to the stop rule, the urgency of an account
// collapses just before it is used up, and conversations move away for nothing.

const H = 3600_000;
const WEEK = 168 * H, FIVE = 5 * H;
// Head start of an account in use. Moving off it costs running conversations their prompt cache, so
// another account has to be clearly more urgent (~1.4x), not a hair ahead.
export const STICKY = 0.5;
// Long enough to use up a small rest, short enough to cost the weekly quota of the others next to nothing:
// 0.1 to 0.15 points per account and week in a simulation of random pools, about double that at an hour.
export const LAST_CALL = H / 2;
// Less than this is not worth moving to. An account in use keeps its last call to the end.
export const WORTH = 0.03;

/** When the weekly quota is lost: at its reset, or when the subscription ends before that. */
function weekEnd(a, now) {
  const reset = a.quota?.d7Reset, ends = Date.parse(a.endsAt ?? '');
  return reset && ends > now ? Math.min(reset, ends) : reset;
}

/** Share of a window that can still be used. Unknown or past its reset: all of it. */
const room = (used, reset, threshold, now) => (used == null || (reset && reset <= now) ? threshold : threshold - used);

function urgency(used, reset, windowMs, floorMs, now) {
  if (used == null || !reset || reset <= now) return 0;
  const left = Math.max(0.01, 1 - used);
  const time = Math.min(1, Math.max(floorMs, reset - now) / windowMs);
  return Math.log2(left / time);
}

export function score(a, now = Date.now()) {
  const q = a.quota || {};
  return urgency(q.d7, weekEnd(a, now), WEEK, 2 * H, now)
    + 0.5 * Math.max(0, urgency(q.h5, q.h5Reset, FIVE, H / 4, now));
}

/** When the account's last call ends, or Infinity when it has none. */
export function lastCall(a, threshold = 0.98, now = Date.now()) {
  const q = a.quota || {};
  const left = Math.min(room(q.h5, q.h5Reset, threshold, now), room(q.d7, q.d7Reset, threshold, now));
  // The margin is for 0.98 - 0.95, which is a hair under 0.03.
  if (left <= 0 || (!a.live?.active && left < WORTH - 1e-9)) return Infinity;
  const ends = [q.h5 != null && q.h5Reset, q.d7 != null && weekEnd(a, now)];
  return Math.min(Infinity, ...ends.filter(t => t > now && t - now <= LAST_CALL));
}

/** 0 can serve, 1 out of quota or needs sign-in, 2 metered API key (costs money: after every plan), 3 disabled. */
export function group(a, threshold = 0.98, now = Date.now()) {
  if (a.disabled) return 3;
  if (a.type === 'apikey') return 2;
  const q = a.quota || {};
  const over = (v, reset) => v != null && v >= threshold && !(reset && reset <= now);
  return over(q.h5, q.h5Reset) || over(q.d7, q.d7Reset) || a.live?.status === 'error' ? 1 : 0;
}

/** `list` sorted, most urgent first; equals keep their current order. */
export function autoOrder(list, { threshold = 0.98, now = Date.now() } = {}) {
  const byUrgency = (x, y) => (x.last === y.last ? y.s - x.s : x.last - y.last);
  return list
    .map(a => ({
      a, g: group(a, threshold, now), last: lastCall(a, threshold, now),
      s: score(a, now) + (a.live?.active ? STICKY : 0),
    }))
    .sort((x, y) => x.g - y.g || (x.g === 0 ? byUrgency(x, y) : 0))
    .map(r => r.a);
}
