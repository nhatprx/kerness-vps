// The state of the pool in words, for the messages of telegram-pool-views.mjs, and the choices they offer.

import { createHash } from 'node:crypto';
import { constants } from 'node:os';

export const THRESHOLDS = [70, 80, 85, 90, 95, 98, 100];
export const CHECKS = { 0: 'off', 60: 'every minute', 300: 'every 5 minutes', 900: 'every 15 minutes', 3600: 'every hour' };
const SPREADS = {
  off: ['off', 'one account after the other'],
  on: ['even', 'new sessions are shared out between equal accounts'],
  'adaptive:burndown': ['adaptive, by what is left', 'the account with the least weekly quota left goes first'],
  'adaptive:pressure': ['adaptive, by time to reset', 'the quota that is left is weighed against the time to its reset'],
  load: ['by load', 'the least busy account goes first'],
};
export const SPREAD_KEYS = Object.keys(SPREADS);

/** Text from outside on one line, shortened without cutting a character in two. */
export function plain(text, max = 60) {
  const all = [...String(text ?? '').toWellFormed().replace(/[\p{Cc}\p{Zl}\p{Zp}]+/gu, ' ').trim()];
  return all.length > max ? `${all.slice(0, max - 1).join('')}…` : all.join('');
}
const ERRNO = new RegExp(`\\b(${Object.keys(constants.errno).join('|')})\\b`);
/** An error for the chat: its first line, without addresses. Files and system codes say nothing there, and could show too much. */
export function cleanError(text) {
  const first = String(text ?? '').split('\n').find(l => l.trim());
  if (!first) return 'it did not say why. Try it in the app.';
  if (/[\\/]/.test(first) || ERRNO.test(first)) {
    return 'the computer could not do it. Try it in the app there, and check that its disk is not full.';
  }
  return plain(first, 300).replace(/\b(localhost|\d+(\.\d+){3})(:\d+)?/g, '(address)');
}

/** What buttons call an account: the same after a rename or a reorder, and not its id. */
export const keyOf = a => createHash('sha256').update(a.id ? `id:${a.id}` : `name:${a.name}`).digest('hex').slice(0, 12);
export const spreadOf = st => st.distribute === 'adaptive' ? `adaptive:${st.scoring || 'burndown'}` : st.distribute;
export const spreadName = key => (SPREADS[key] || SPREADS.off)[0];
export const spreadAbout = key => SPREADS[key][1];
/** Which run of the proxy a question is about. */
export const runKey = s => (s.startedAt || 0).toString(36);

export const onOff = v => v ? 'on' : 'off';
export const capital = t => t[0].toUpperCase() + t.slice(1);
export const providerName = p => p === 'codex' ? 'Codex' : 'Claude';
export const kindOf = a => `${providerName(a.provider)}${a.tier ? ` ${a.tier}` : ''}`;
export const checkText = seconds => CHECKS[seconds] || `every ${seconds} seconds`;
const percent = v => `${Math.round(v * 1000) / 10}%`;
const some = names => names.slice(0, 3).map(n => plain(n)).join(', ') + (names.length > 3 ? ` and ${names.length - 3} more` : '');

function timeLeft(at) {
  const m = Math.round((at - Date.now()) / 60_000);
  if (m <= 0) return 'now';
  if (m < 60) return `in ${m} min`;
  if (m < 1440) return `in ${Math.floor(m / 60)} h ${m % 60} min`;
  return `in ${Math.floor(m / 1440)} d ${Math.floor(m % 1440 / 60)} h`;
}
function health(a) {
  if (a.live?.status === 'error' || a.live?.error) return 'has an error, see the app';
  if (a.mirrored) return 'not signed in';
  if (a.cordoned || a.live?.active) return '';
  if (a.live?.unavailable) return 'paused';
  return a.live ? 'ready' : '';
}
export function stateOf(a) {
  if (a.disabled) return 'off';
  return [a.live?.active && 'in use', health(a), a.cordoned && 'takes no new conversations'].filter(Boolean).join(', ');
}
export function usageOf(a) {
  const { h5, d7 } = a.quota || {};
  const parts = [h5 != null && `5-hour quota ${percent(h5)}`, d7 != null && `week ${percent(d7)}`].filter(Boolean);
  return parts.length ? `${parts.join(', ')} used` : '';
}

/** Why an account cannot be put to use now, or null. The engine takes a like name for one it has not loaded. */
export function notUsable(s, a) {
  if (!s.up) return 'the proxy is off.';
  if (a.mirrored) return 'it is not signed in. Sign in to it in the app.';
  if (!s.accounts.some(x => x.live)) return 'the proxy does not answer right now.';
  return a.live ? null : 'the running proxy has not loaded this account. Sign in to it again in the app.';
}

export const sessions = n => `${n} active session${n === 1 ? '' : 's'}`;
export function proxyText(s) {
  if (!s.up) return 'The proxy is off.';
  return s.sessions?.active == null ? 'The proxy is on.' : `The proxy is on, with ${sessions(s.sessions.active)}.`;
}
export function ruleText({ stop }) {
  if (stop.mode === 'off') return 'off';
  const n = stop.accounts.length;
  if (n === 1) return 'when the chosen account is out';
  return stop.mode === 'any' ? `when any of ${n} chosen accounts is out` : `when the ${n} chosen accounts are all out`;
}
export function awakeText({ awake }) {
  if (!awake.supported) return 'not on this system';
  if (!awake.wanted) return 'off';
  return awake.active ? 'on' : 'on, once the proxy runs';
}
export const stoppedText = x => `${providerName(x.provider)} requests are stopped, as set. ${x.unusable ? 'Cannot be used (signed out or refused)' : 'Out of quota'}: ${some(x.accounts)}.`
  + (x.until ? ` The quota resets ${timeLeft(x.until)}.` : '');
