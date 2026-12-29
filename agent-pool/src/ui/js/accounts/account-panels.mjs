// The markup of the three tabs on the page of one account.

import { esc } from '../base/dom.mjs';
import { state } from '../base/pool-state.mjs';
import { quotaBlock } from '../base/quota-view.mjs';
import { fmtAgo, fmtNum, localDay } from '../base/text-format.mjs';

const row = (title, note, control) => `<div class="crow"><div class="t">${title}<small>${note}</small></div>${control}</div>`;
const button = (action, label, more = '') => `<button data-a="${action}" ${more}>${label}</button>`;
const toggle = (name, on) =>
  `<label class="switch"><input type="checkbox" data-d="${name}" ${on ? 'checked' : ''}><span></span></label>`;
const buttons = html => `<div class="btns">${html}</div>`;

function quotaSource(a) {
  if (a.quotaSource === 'live') return 'live';
  if (a.quotaSource !== 'saved') return 'no data yet';
  return `last saved${a.quota?.seenAt ? ` · ${fmtAgo(a.quota.seenAt)}` : ''}`;
}
export function quotaPanel(a) {
  const q = a.quota || {}, live = a.live;
  const blocks = [quotaBlock('5-hour session', q.h5, q.h5Reset), quotaBlock('Week (all models)', q.d7, q.d7Reset)];
  if (q.sonnet != null) blocks.push(quotaBlock('Week · Sonnet', q.sonnet, q.sonnetReset));
  if (q.fable != null) blocks.push(quotaBlock('Week · Fable', q.fable, q.fableReset));
  return `
    <div class="sect"><h4>Quota <small>${quotaSource(a)}</small></h4>${blocks.join('')}</div>
    <div class="sect"><h4>Usage ${live ? '' : '<small>proxy off</small>'}</h4><div class="stats">
      <div><b>${live ? live.sessions : '—'}</b><span>sessions</span></div>
      <div><b>${live ? fmtNum(live.requests) : '—'}</b><span>requests</span></div>
      <div><b>${live ? fmtNum(live.tokens) : '—'}</b><span>tokens</span></div>
      <div><b class="when">${live?.lastUsed ? fmtAgo(live.lastUsed) : '—'}</b><span>last used</span></div>
    </div></div>`;
}

function orderRow(a) {
  const i = state.accounts.indexOf(a), n = state.accounts.length, auto = state.autoOrder;
  const how = auto
    ? 'set automatically. Turn off Auto order in the list to change it.'
    : 'the top of the list is used first. You can also drag cards in the list.';
  const up = button('move-up', '↑ Up', i <= 0 || auto ? 'disabled' : '');
  const down = button('move-down', '↓ Down', i >= n - 1 || auto ? 'disabled' : '');
  return row('Order', `${i + 1} of ${n} · ${how}`, buttons(up + down));
}
function endRow(a) {
  const ends = localDay(a.endsAt);
  const note = ends ? `Stops being used on ${esc(ends)}` : 'Not set: the account has no end date';
  const clear = ends ? button('ends-clear', 'Clear', 'class="ghost"') : '';
  return row('End date', note, buttons(button('ends', ends ? 'Change…' : 'Set…') + clear));
}
function proxyRow(a) {
  const own = a.routing ? esc(a.routing) : '';
  const note = own ? `<span class="val" title="${own}">${own}</span>` : 'Not set: requests go out directly';
  const more = own ? button('routing-check', 'Check', 'class="ghost"') + button('routing-clear', 'Clear', 'class="ghost"') : '';
  return row('Own proxy', note, buttons(button('routing', own ? 'Change…' : 'Set…') + more));
}
export const settingsPanel = a => `
  <div class="sect"><h4>Rotation</h4>
    ${row('Enabled', 'The account takes part in rotation', toggle('enabled', !a.disabled))}
    ${row('Cordon', 'No new conversations; the ones already on it stay', toggle('cordon', a.cordoned))}
    ${orderRow(a)}
  </div>
  <div class="sect"><h4>Limits &amp; network</h4>${endRow(a)}${proxyRow(a)}</div>`;

export function actionsPanel(a) {
  const needsProxy = state.up ? '' : 'disabled title="Needs the proxy running"';
  return `
    <div class="sect"><h4>Account</h4>
      ${row('Use this account', 'Send new conversations here now', button('switch', 'Use', `class="primary" ${needsProxy}`))}
      ${a.type === 'apikey' ? '' : row('Sign in again', 'Get a fresh token in the browser', button('relogin', 'Sign in'))}
      ${row('Release conversations', 'Unpin every conversation held by this account', button('release', 'Release', needsProxy))}
      ${row('Rename', 'Change the name shown everywhere', button('rename', 'Rename…'))}
    </div>
    <div class="sect danger-zone"><h4>Danger zone</h4>
      ${row('Remove account', 'Deletes it from Agent Pool. This cannot be undone.', button('remove', 'Remove', 'class="danger"'))}
    </div>`;
}
