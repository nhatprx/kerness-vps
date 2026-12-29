// Agent Pool: which accounts keep-warm leaves alone beyond its own rules, so that it never spends more than one message
// per account and window.

// How long an account rests that does not say when its window ends. Less than the 5 hours of a window, since accounts are
// started one after the other: the last one must be free again when a schedule comes round.
const REST_MS = (5 * 60 - 10) * 60_000;

/** What tells two accounts apart that share a name or a person. @param {Record<string, any>} account */
export const keyOf = account => account.id || account.name;

/** @type {WeakMap<object, number>} */
const rests = new WeakMap();
/** Notes that a warm-up of this account succeeded. One that says when its window ends needs no note: that is looked at.
 *  @param {Record<string, any>} account @param {number} now */
export function noteWarmed(account, now) {
  if (account.quota?.unified5hReset > now) rests.delete(account);
  else rests.set(account, now + REST_MS);
}
/** Until when the account rests, or null. @param {Record<string, any>} account @param {number} now @returns {number|null} */
export function restsUntil(account, now) {
  const until = rests.get(account);
  return until !== undefined && until > now ? until : null;
}

/** Whether rotation leaves the account alone for its weekly quota.
 *  @param {Record<string, any>} account @param {number} now @param {any} manager  the account manager */
export function weekSpent(account, now, manager) {
  const { unified7d: used, unified7dReset: ends } = account.quota || {};
  return used != null && used >= (manager.thresholdFor?.('unified7d', account) ?? 1) && !(ends && now >= ends);
}

/** Why the account gets no warm-up now, or null.
 *  @param {Record<string, any>} account @param {number} now @param {any} manager @returns {string|null} */
export function heldBack(account, now, manager) {
  if (weekSpent(account, now, manager)) return 'weekly quota used up to the threshold';
  return restsUntil(account, now) ? 'started less than 5 hours ago' : null;
}
