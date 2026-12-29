// The Overview tab: figures of the pool, the accounts in use now, the average quota.

import { $, esc } from '../base/dom.mjs';
import { state } from '../base/pool-state.mjs';
import { bar, modelChips, providerName, quotaBlock } from '../base/quota-view.mjs';
import { fmtAgo, fmtIn, fmtNum, pct } from '../base/text-format.mjs';
import { openDetails } from '../accounts/account-details.mjs';
import { choose, keyOf } from '../accounts/chosen-account.mjs';

// A stopped provider serves nothing; a notice says so.
const stoppedProviders = () => new Set((state.stopped || []).map(x => x.provider));
/** The accounts in use now, one per provider that is not stopped. */
const inUse = stopped => state.accounts.filter(a => a.live?.active && !stopped.has(a.provider));
const failed = a => a.live && (a.live.status === 'error' || a.live.error);

function average(accounts, window) {
  const known = accounts.map(a => a.quota[window]).filter(v => v != null);
  return known.length ? known.reduce((x, y) => x + y, 0) / known.length : null;
}
function averageBlock(label, v) {
  const used = v == null ? '—' : `${pct(v)}% used`;
  return `<div class="qbig"><div class="lbl"><span>${label}</span><span>${used}</span></div>${bar(v)}</div>`;
}
// Set by the user in Settings: say so where they look first, with when it ends.
function stoppedNotice(s) {
  const until = s.until ? ` Quota ${fmtIn(s.until)}.` : '';
  return `<div class="callout warn stopped"><b>${providerName(s)} requests are stopped.</b>
    ${s.unusable ? 'Cannot be used (signed out or refused)' : 'Out of quota'}: ${s.accounts.map(esc).join(', ')}.${until}</div>`;
}

function servingBlock(a, showProvider) {
  const q = a.quota || {}, name = esc(a.name);
  const at = a.live?.lastUsed;
  return `<div class="sect"><h4>Serving now${showProvider ? ` · ${providerName(a)}` : ''}</h4>
    <div class="cur-top"><button class="cur-name" data-pick="${esc(keyOf(a))}" title="${name}">${name}</button>${modelChips(a)}
      <small>${at ? fmtAgo(at) : ''}</small></div>
    ${quotaBlock('5-hour session', q.h5, q.h5Reset)}${quotaBlock('Week', q.d7, q.d7Reset)}</div>`;
}
// The accounts in use now, one per provider: their models and their own quota.
function servingHtml(stopped) {
  const using = inUse(stopped);
  if (state.up && using.length) return using.map(a => servingBlock(a, using.length > 1)).join('');
  let why = 'The proxy is off.';
  if (state.up) why = stopped.size ? 'Stopped.' : 'No account in use yet.';
  return `<div class="sect"><h4>Serving now</h4><div class="sempty">${why}</div></div>`;
}

const tile = (value, label, more = '') => `<div class="tile"><b${more}>${value}</b><span>${label}</span></div>`;
function tilesHtml(using, current, ready) {
  const all = state.accounts, requests = all.reduce((n, a) => n + (a.live?.requests || 0), 0);
  return `<div class="tiles">
    ${tile(current ? esc(current) : '—', 'in use', ` class="sm" title="${esc(using.join('\n'))}"`)}
    ${tile(`${ready.length}<span class="of">/${all.length}</span>`, 'ready')}
    ${tile(state.sessions?.active ?? '—', 'active sessions')}
    ${tile(state.up ? fmtNum(requests) : '—', 'requests')}
  </div>`;
}

let drawn = '';
export function drawOverview() {
  const all = state.accounts, stopped = stoppedProviders();
  const using = inUse(stopped).map(a => a.name);
  const current = using.length > 1 ? `${using.length} accounts` : using[0];
  const shown = all.map(a => [a.name, a.disabled, a.cordoned, a.quota, a.live?.status, a.live?.requests, a.live?.active, a.live?.lastUsed]);
  const minute = Math.floor(Date.now() / 60000);
  const key = JSON.stringify([shown, current, state.up, state.sessions, state.stopped, minute]);
  if (key === drawn) return;
  drawn = key;
  const usable = all.filter(a => !a.disabled && !a.mirrored && !failed(a));
  const ready = usable.filter(a => !a.cordoned && !a.live?.unavailable), known = usable.filter(a => a.quota);
  $('#overviewBox').innerHTML = `${(state.stopped || []).map(stoppedNotice).join('')}
    ${tilesHtml(using, current, ready)}
    <div class="serving">
      ${servingHtml(stopped)}
      <div class="sect"><h4>Average quota <small>${known.length} accounts reporting</small></h4>
        ${averageBlock('5-hour session', average(known, 'h5'))}${averageBlock('Week', average(known, 'd7'))}</div>
    </div>`;
}

$('#overviewBox').addEventListener('click', e => {
  const b = e.target.closest('[data-pick]');
  if (!b) return;
  const a = state.accounts.find(x => keyOf(x) === b.dataset.pick);
  if (!a) return;
  choose(a);
  openDetails();
});
