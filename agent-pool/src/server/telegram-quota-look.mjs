// The quota as a rich message: a frame for each account, with a line for what is left of each window.

import { hasReset, percent } from './quota-alerts.mjs';
import { inline } from './telegram-blocks.mjs';
import { PROVIDERS, WINDOWS, age, clock, plain, providerOf, stateOf } from './telegram-quota.mjs';

const LINE = 10;
const NAMES = { h5: '5h', d7: 'Week', sonnet: 'Sonnet', fable: 'Fable' };

/** Heavy for what is left, light for what is used. Neither end is reached before it is so. */
function line(left) {
  const n = left <= 0 ? 0 : left >= 100 ? LINE : Math.min(LINE - 1, Math.max(1, Math.round(left * LINE / 100)));
  return `<code>${'━'.repeat(n)}${'─'.repeat(LINE - n)}</code>`;
}
const row = (...cells) => `<tr>${cells.map(c => `<td>${c}</td>`).join('')}</tr>`;
const wide = words => `<tr><td colspan="4">${words}</td></tr>`;

function windowRow(q, key, now) {
  const due = q[`${key}Reset`], name = NAMES[key];
  if (hasReset(due, now)) return row(name, 'has reset', '', '');
  if (q[key] == null) return row(name, 'no figure yet', '', '');
  const left = 100 - percent(q[key]);
  return row(name, line(left), `${left}%`, due ? `resets ${clock(due, now)}` : '');
}
/** A frame of its own for each account, so that the figures of one are not taken for another's. */
function card(a, about) {
  const using = a.live?.active && !about.halted.has(providerOf(a)), q = a.quota, state = inline(stateOf(a, about.threshold, about.now));
  const words = [`<b>${inline(plain(a.name))}</b>`, using && 'in use', state].filter(Boolean).join(' · ');
  // Telegram colors a heading of a table: only the account in use has one.
  const head = using ? `<tr><th colspan="4" align="left">${words}</th></tr>` : wide(words);
  const framed = rows => `<table bordered compact>${head}${rows}</table>`;
  if (a.type === 'apikey') return framed(wide('API key: has no quota'));
  if (!q) return framed(wide('Not measured yet'));
  const keys = [...WINDOWS.map(([k]) => k), ...['sonnet', 'fable'].filter(k => q[k] != null && !hasReset(q[`${k}Reset`], about.now))];
  const old = age(a, about.now, at => clock(at, about.now));       // by the clock, as the message stands there for long
  return framed(keys.map(k => windowRow(q, k, about.now)).join('') + (old && wide(`<i>${old}</i>`)));
}

/** @param o what overview() returns @param only 'claude', 'codex' or anything else for both */
export function quotaHtml(o, only, now = Date.now()) {
  const about = { threshold: (o.settings?.threshold ?? 98) / 100, halted: new Set((o.stopped || []).map(providerOf)), now };
  const groups = Object.keys(PROVIDERS).filter(p => !Object.hasOwn(PROVIDERS, only) || p === only)
    .map(p => [p, o.accounts.filter(a => providerOf(a) === p)]).filter(([, list]) => list.length);
  const cards = groups.map(([p, list]) => `<h3>${PROVIDERS[p]}</h3>${list.map(a => card(a, about)).join('')}`).join('<hr/>');
  // With the day, and what to expect: when the app is closed or the computer sleeps, nobody is there to say that this is old.
  const day = new Date(now).toLocaleString('en-GB', { weekday: 'short', day: 'numeric', month: 'short' });
  return `${cards}<footer>Quota left on ${day}, ${clock(now, now)}. Renewed every minute while Agent Pool runs.</footer>`;
}
