// Telegram: /quota, /claude and /codex, the quota of the accounts as a message with a Refresh button. It
// only words what the app's page shows (overview.mjs), so asking for it spends no quota. A long
// list becomes pages of one message: Refresh then needs to know nothing but its button, also after a restart.

import { hasReset, percent } from './quota-alerts.mjs';

export const QUOTA_COMMANDS = [
  ['quota', 'Quota of all accounts'], ['claude', 'Quota of the Claude accounts'], ['codex', 'Quota of the Codex accounts'],
];
export const PROVIDERS = { claude: 'Claude', codex: 'Codex' };
const PAGE = 3500, MAX_NAME = 60;         // Telegram takes 4096 characters
const HOLD = 3000;                        // quick taps get the figures of the first
const OLD = 10 * 60_000;                  // figures older than this say so, even with the proxy on
export const WINDOWS = [['h5', '5-hour'], ['d7', 'Week']], OF_MODELS = [['sonnet', 'Sonnet, week'], ['fable', 'Fable, week']];
// The engine's reasons (unavailableReason) in words. Any other is a pause, as on the page.
const REASONS = {
  quota: 'out of quota', exhausted: 'out of quota', 'upstream-rejected': 'out of quota', throttled: 'limited',
  capped: 'at the limit you set', 'spend-capped': 'at the limit you set',
  error: 'error', credential: 'error', entitlement: 'error', billing: 'error', routing: 'error',
};

export const providerOf = a => a.provider === 'codex' ? 'codex' : 'claude';
/** A name as plain words: nothing in it may be taken for formatting. */
export function plain(name) {
  const s = String(name ?? '').replace(/[*`\0]/g, '').replace(/\s+/g, ' ').replace(/\]\(/g, '] (').trim() || 'No name';
  const all = [...s];
  return all.length > MAX_NAME ? all.slice(0, MAX_NAME).join('') + '…' : s;
}
export function span(ms) {
  const m = Math.max(1, Math.round(ms / 60_000)), d = Math.floor(m / 1440), h = Math.floor(m % 1440 / 60);
  const parts = d ? [[d, 'd'], [h, 'h']] : [[h, 'h'], [m % 60, 'm']];
  return parts.filter(([n]) => n).map(([n, unit]) => n + unit).join(' ');
}
export function clock(at, now) {
  const today = new Date(at).toDateString() === new Date(now).toDateString();
  return new Date(at).toLocaleString('en-GB', { ...(today ? {} : { weekday: 'short' }), hour: '2-digit', minute: '2-digit' });
}

function windowLine(q, key, label, now) {
  const used = q[key], due = q[`${key}Reset`];
  if (hasReset(due, now)) return `${label}: has reset, not measured since`;
  if (used == null) return `${label}: no figure yet`;
  return `${label}: ${percent(used)}% used${due ? `, resets in ${span(due - now)} (${clock(due, now)})` : ''}`;
}
/** How old the oldest of the figures shown is. @param said (at) => when that was, in words */
export function age(a, now, said = at => (now - at < 60_000 ? 'just now' : `${span(now - at)} ago`)) {
  const q = a.quota, shown = [...WINDOWS, ...OF_MODELS].filter(([k]) => q[k] != null && !hasReset(q[`${k}Reset`], now));
  const stamps = shown.map(([k]) => q[`${k}At`]);
  if (!stamps.length) return '';
  const known = stamps.filter(Boolean), at = Math.min(...known);
  if (a.quotaSource === 'saved') return `Last known figures, ${known.length === stamps.length ? `measured ${said(at)}` : 'of unknown age'}`;
  return known.length && now - at > OLD ? `Measured ${said(at)}` : '';
}
/** What is to be said of an account besides its figures. */
export function stateOf(a, threshold, now) {
  if (a.disabled) return 'off';
  if (a.mirrored) return 'not signed in, see Agent Pool';
  const L = a.live, word = L?.unavailable && (REASONS[L.unavailable] || 'paused');
  if (L?.status === 'error' || L?.error || word === 'error') return 'error, see Agent Pool';
  const until = Date.parse(L?.rateLimitedUntil ?? '');
  if (word === 'limited' && until > now) return `limited until ${clock(until, now)} (${span(until - now)} left)`;
  if (L) return word || '';
  const out = WINDOWS.some(([k]) => a.quota?.[k] >= threshold && !hasReset(a.quota[`${k}Reset`], now));
  return [out && 'out of quota', a.cordoned && 'paused'].filter(Boolean).join(', ');
}
function accountBlock(a, { threshold, halted, now }) {
  const using = a.live?.active && !halted.has(providerOf(a)) && 'in use', q = a.quota;
  const lines = [[`**${plain(a.name)}**`, using, stateOf(a, threshold, now)].filter(Boolean).join(' · ')];
  if (a.type === 'apikey') return [...lines, 'API key: has no quota'].join('\n');
  const models = OF_MODELS.filter(([k]) => q?.[k] != null && !hasReset(q[`${k}Reset`], now));
  if (!q || (!models.length && WINDOWS.every(([k]) => q[k] == null && !q[`${k}Reset`]))) return [...lines, 'Not measured yet'].join('\n');
  return [...lines, ...[...WINDOWS, ...models].map(([k, label]) => windowLine(q, k, label, now)), age(a, now)].filter(Boolean).join('\n');
}
function providerLine(p, list, stopped, now) {
  const s = stopped.find(x => providerOf(x) === p), name = `**${PROVIDERS[p]}**`;
  if (s?.unusable) return `${name} is stopped: the chosen accounts cannot be used (signed out or refused).`;
  if (s) return `${name} is stopped: out of quota${s.until > now ? ` until ${clock(s.until, now)} (${span(s.until - now)} left)` : ''}.`;
  const using = list.filter(a => a.live?.active).map(a => plain(a.name));
  return `${name}: ${using.length ? `${using.join(', ')} in use` : 'no account in use'}.`;
}
/** Blocks under their provider's heading, on as many pages as they need; an account is never cut in two. */
function paged(top, groups) {
  const pages = [];
  let page = top;
  for (const [p, blocks] of groups) {
    const head = `**${PROVIDERS[p].toUpperCase()}** · ${blocks.length} ${blocks.length > 1 ? 'accounts' : 'account'}`;
    blocks.forEach((block, i) => {
      const next = i ? block : `${head}\n\n${block}`;
      if (page.length + next.length <= PAGE) { page += `\n\n${next}`; return; }
      pages.push(page);
      page = `${head}${i ? ', continued' : ''}\n\n${block}`;
    });
  }
  return [...pages, page];
}

/**
 * The quota as pages of text, in the Markdown telegram.mjs sends.
 * @param o what overview() returns @param only 'claude', 'codex' or anything else for both
 */
export function quotaPages(o, only, now = Date.now()) {
  const one = Object.hasOwn(PROVIDERS, only) ? PROVIDERS[only] : null, stopped = o.stopped || [];
  const groups = (one ? [only] : Object.keys(PROVIDERS)).map(p => [p, o.accounts.filter(a => providerOf(a) === p)])
    .filter(([, list]) => list.length);
  if (!groups.length) return [`There are no ${one ? `${one} ` : ''}accounts yet. Add one in Agent Pool: Add account.`];
  const about = { threshold: (o.settings?.threshold ?? 98) / 100, halted: new Set(stopped.map(providerOf)), now };
  const top = o.accounts.some(a => a.live) ? groups.map(([p, list]) => providerLine(p, list, stopped, now)).join('\n')
    : `${o.up ? 'The proxy does not answer right now' : 'The proxy is off'}. These are the last known figures.`;
  const pages = paged(top, groups.map(([p, list]) => [p, list.map(a => accountBlock(a, about))]));
  const title = `**${one ? `${one} quota` : 'Quota'}** · at ${clock(now, now)}`;
  return pages.map((t, i) => `${title}${pages.length > 1 ? ` · page ${i + 1} of ${pages.length}` : ''}\n${t}`);
}

/**
 * @param overview what the app's page shows @param send (text, extra): a new message
 * @param edit (message id, text, buttons): changes a message; throws what Telegram answers
 */
export function createQuota({ overview, send, edit }) {
  const failed = 'The quota could not be read. Open Agent Pool to see why.';
  let seen = { at: 0, view: null };       // the last look at the accounts
  let shown = { id: null, at: 0 };        // the message that was changed last
  let quietUntil = 0;                     // Telegram asked to wait
  let line = Promise.resolve();           // taps, one after the other: each looks at what the one before it changed
  async function message(only, wanted) {
    if (Date.now() - seen.at >= HOLD) seen = { view: await overview(), at: Date.now() };
    const pages = quotaPages(seen.view, only, seen.at), n = Math.min(Math.max(0, wanted), pages.length - 1);
    const to = (text, page, kind) => ({ text, callback_data: `quota:${only}:${page}:${kind}` });
    const turn = [n > 0 && to('Previous', n - 1, 'page'), n < pages.length - 1 && to('Next', n + 1, 'page')].filter(Boolean);
    return { text: pages[n], buttons: [...(turn.length ? [turn] : []), [to('Refresh', n, 'new')]] };
  }
  function refused(e) {
    if (e.retryAfter) quietUntil = Date.now() + e.retryAfter * 1000;
    return e.code === 400 ? 'This message can no longer be changed. Send /quota for a new one.'
      : 'Not updated: Telegram did not take it. Try again later.';
  }
  async function change(data, id) {
    const [, only, page, kind] = data.split(':'), now = Date.now();
    if (now < quietUntil) return { notice: `Telegram allows no change right now. Try again in ${span(quietUntil - now)}.` };
    if (kind === 'new' && shown.id === id && now - shown.at < HOLD) return { notice: 'Updated a moment ago.' };
    const m = await message(only, Number(page) || 0).catch(() => null);
    if (!m) return { notice: failed };
    const failure = await edit(id, m.text, m.buttons).then(() => null, e => e), same = /not modified/.test(failure?.message);
    if (failure && !same) return { notice: refused(failure) };
    shown = { id, at: Date.now() };         // only now: after a failure the next tap tries again
    return same ? { notice: 'Nothing has changed.' } : {};
  }
  return {
    /** @returns {Promise<boolean>} whether the text was one of these commands, which is then answered */
    async command(text) {
      const [, name, arg] = text.match(/^\/(quota|claude|codex)(?:@\w+)?(?:\s+(\S+))?(?=\s|$)/i) || [];
      if (!name) return false;
      const asked = (name.toLowerCase() === 'quota' ? arg || '' : name).toLowerCase();
      const m = await message(Object.hasOwn(PROVIDERS, asked) ? asked : 'all', 0).catch(() => null);
      send(m?.text ?? failed, m ? { reply_markup: { inline_keyboard: m.buttons } } : {});
      return true;
    },
    /** A button under such a message. @returns {Promise<{ notice?: string }>} */
    press(data, id) {
      const done = line.then(() => change(data, id));
      line = done.catch(() => {});          // the caller is told; the next tap goes on
      return done;
    },
  };
}
