// The page of one account: its head, its three tabs, and opening and closing it.

import { $, $$, esc } from '../base/dom.mjs';
import { state } from '../base/pool-state.mjs';
import { health } from '../base/quota-view.mjs';
import { actionsPanel, quotaPanel, settingsPanel } from './account-panels.mjs';
import { drawAccounts, drawRound, selectedAccount } from './chosen-account.mjs';

const PANELS = { quota: quotaPanel, settings: settingsPanel, actions: actionsPanel };
const PROVIDERS = { openai: 'Codex', codex: 'Codex', anthropic: 'Claude' };

let tab = 'quota', drawn = '';

export const detailsOpen = () => $('#detailModal').classList.contains('on');
export function openDetails() {
  drawn = '';
  tab = 'quota';
  $('#detailModal').classList.add('on');
  drawAccounts();
}
export function closeDetails() {
  $('#detailModal').classList.remove('on');
  if (state) drawAccounts();
}

function drawHead(a) {
  const h = health(a), email = a.email !== a.name ? a.email : '';
  $('#detailTitle').textContent = a.name;
  $('#detailTitle').title = a.name;
  $('#detailSub').innerHTML = [email, PROVIDERS[a.provider] || a.provider, a.tier].filter(Boolean).map(esc).join(' · ');
  $('#detailStatus').className = `tag ${h.cls}`;
  $('#detailStatus').textContent = h.text;
  $('#detailDot').className = `sdot ${h.cls}${a.live?.active ? ' active' : ''}`;
  for (const b of $$('#detailTabs button')) b.classList.toggle('on', b.dataset.dtab === tab);
}
const NO_TOKEN = '<div class="callout warn">This account was copied from the main proxy, so it has no token. '
  + 'Use <b>Sign in again</b> in Actions to give Agent Pool its own.</div>';

// Leaves the page alone while somebody types in it.
const typing = () => $('#detail').contains(document.activeElement) && document.activeElement.matches('input');

export function drawDetails() {
  if (!detailsOpen()) return;
  const a = selectedAccount();
  if (!a) return closeDetails();
  const key = JSON.stringify([a, state.up, state.settings?.threshold, state.autoOrder, tab, drawRound]);
  if (key === drawn || typing()) return;
  drawn = key;
  drawHead(a);
  const error = a.live?.error ? `<div class="callout warn">${esc(a.live.error)}</div>` : '';
  $('#detail').innerHTML = `<div class="dpanel">${a.mirrored ? NO_TOKEN : ''}${error}${PANELS[tab](a)}</div>`;
}

$('#btnCloseDetail').onclick = closeDetails;
$('#detailTabs').onclick = e => {
  const b = e.target.closest('[data-dtab]');
  if (!b || b.dataset.dtab === tab) return;
  tab = b.dataset.dtab;
  drawn = '';
  drawDetails();
};
