// The Accounts tab: one card per account, in the order they are used.

import { $, esc } from '../base/dom.mjs';
import { loadOverview, state } from '../base/pool-state.mjs';
import { bar, health, modelChips, pctText, resetCell } from '../base/quota-view.mjs';
import { api } from '../base/server-api.mjs';
import { toast } from '../base/toast.mjs';
import { openAddAccount } from './add-account.mjs';
import { detailsOpen, openDetails } from './account-details.mjs';
import { isDragging } from './account-order.mjs';
import { choose, chooseExisting, drawRound, forgetDrawn, keyOf, selected } from './chosen-account.mjs';

function tags(a, h) {
  const showHealth = h.cls === 'bad' || h.cls === 'warn' || a.disabled;
  return [
    a.tier ? `<span class="tag">${esc(a.tier)}</span>` : '',
    a.cordoned ? '<span class="tag warn">cordon</span>' : '',
    showHealth ? `<span class="tag ${h.cls}">${h.text}</span>` : '',
    a.live?.active ? '<span class="tag ok">in use</span>' : '',
    modelChips(a),
  ].join('');
}
const quotaRow = (label, v, reset) =>
  `<div class="qrow"><span>${label}</span>${bar(v)}<span class="pct">${pctText(v)}</span>${resetCell(reset)}</div>`;

function cardHtml(a, i, open) {
  const h = health(a), q = a.quota || {}, name = esc(a.name);
  const classes = `acct${open && keyOf(a) === selected ? ' sel' : ''}${a.disabled ? ' off' : ''}`;
  const canDrag = state.accounts.length > 1 && !state.autoOrder;
  const hint = state.autoOrder ? 'The top account is used first' : 'Drag to change the order: the top account is used first';
  return `<button class="${classes}" data-i="${i}" draggable="${canDrag}" title="${hint}">
    <div class="acct-top"><span class="sdot ${h.cls}${a.live?.active ? ' active' : ''}" title="${h.text}"></span>
      <span class="nm" title="${name}">${name}</span></div>
    ${quotaRow('5h', q.h5, q.h5Reset)}
    ${quotaRow('Week', q.d7, q.d7Reset)}
    <div class="meta">${tags(a, h)}</div>
  </button>`;
}
const EMPTY = '<div class="empty">No accounts yet.<br><br><button class="primary" data-add>Add account</button></div>';

let drawn = '';
export function drawAccountList() {
  const list = state.accounts, open = detailsOpen();
  chooseExisting();
  $('#acctCount').textContent = list.length || '';
  $('#autoOrder').checked = !!state.autoOrder;
  $('#orderHint').textContent = state.autoOrder ? 'Expiring quota goes first' : 'Drag to set the order';
  const minute = Math.floor(Date.now() / 60000);
  const key = JSON.stringify([list, open && selected, state.settings?.threshold, state.autoOrder, minute, drawRound]);
  if (key === drawn || isDragging()) return;
  drawn = key;
  $('#acctList').innerHTML = list.map((a, i) => cardHtml(a, i, open)).join('') || EMPTY;
}

$('#acctList').addEventListener('click', e => {
  if (e.target.closest('[data-add]')) return openAddAccount();
  const b = e.target.closest('.acct');
  if (!b) return;
  choose(state.accounts[Number(b.dataset.i)]);
  openDetails();
});
$('#btnRefresh').onclick = () => {
  forgetDrawn();
  loadOverview();
};
$('#autoOrder').onchange = async e => {
  const box = e.target, on = box.checked;
  box.disabled = true;
  try {
    await api('/api/accounts/auto-order', { on });
    toast(on ? 'Accounts are ordered automatically' : 'Your own order is back');
  } catch (err) {
    toast(err.message);
  }
  box.disabled = false;
  forgetDrawn();
  loadOverview();
};
