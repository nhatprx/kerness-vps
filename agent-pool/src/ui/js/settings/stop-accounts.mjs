// Settings, Rotation: which accounts being out of quota stops requests. Accounts are kept by id: names change.

import { $, $$, esc } from '../base/dom.mjs';
import { state } from '../base/pool-state.mjs';
import { api } from '../base/server-api.mjs';

let before = null;   // what was set when the page was opened

const chosen = () => [...$$('#stopList input:checked')].map(i => i.value).sort();
function read() {
  const mode = $('#stopMode').value;
  return { mode, accounts: mode === 'off' ? [] : chosen() };
}

function accountRow(a, ids) {
  const tags = [a.provider === 'codex' ? 'Codex' : '', a.tier].filter(Boolean).map(t => `<span class="tag">${esc(t)}</span>`);
  return `<label class="pick${a.disabled ? ' off' : ''}" title="${esc(a.name)}">
    <input type="checkbox" value="${esc(a.id)}" ${ids.includes(a.id) ? 'checked' : ''}>
    <span class="nm">${esc(a.name)}</span>${tags.join('')}</label>`;
}
export function fillStop(rule) {
  const ids = rule?.accounts || [], accounts = (state?.accounts || []).filter(a => a.id);
  $('#stopMode').value = rule?.mode || 'off';
  $('#stopList').innerHTML = accounts.map(a => accountRow(a, ids)).join('') || '<div class="rempty">No accounts yet</div>';
  drawStop();
  before = read();
}
function drawStop() {
  const off = $('#stopMode').value === 'off', n = chosen().length;
  $('#stopList').hidden = off;
  $('#stopHint').textContent = n ? `${n} chosen` : 'Choose accounts below';
  if (off) $('#stopHint').textContent = '';
}

export function stopChanged() {
  const now = read();
  return now.mode !== before.mode || now.accounts.join() !== before.accounts.join();
}
export function checkStop() {
  const now = read();
  if (stopChanged() && now.mode !== 'off' && !now.accounts.length) throw new Error('Choose the accounts to stop on');
}
export const saveStop = () => api('/api/stop-rule', read());

$('#stopList').onchange = drawStop;
$('#stopMode').addEventListener('change', drawStop);
