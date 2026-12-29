// Order = priority: the card at the top is used first. Drag a card, or move it by one from its details;
// the new order is saved for all.

import { $, $$ } from '../base/dom.mjs';
import { loadOverview, state } from '../base/pool-state.mjs';
import { api } from '../base/server-api.mjs';
import { toast } from '../base/toast.mjs';
import { drawAccounts, forgetDrawn, keyOf } from './chosen-account.mjs';

let dragFrom = null, orderThen = '';      // the card that is dragged, and the accounts as they were when that began
const orderNow = () => JSON.stringify(state.accounts.map(keyOf));
export const isDragging = () => dragFrom != null;

function saveOrder(list) {
  state.accounts = list.map((a, i) => ({ ...a, priority: i }));
  forgetDrawn();
  drawAccounts();
  api('/api/accounts/order', { accounts: list.map(a => ({ index: a.index, name: a.name })) })
    .catch(e => toast(e.message)).finally(loadOverview);
}
export function moveAccount(from, to) {
  const list = state.accounts.slice();
  if (from === to || to < 0 || to >= list.length) return;
  const [moved] = list.splice(from, 1);
  list.splice(to, 0, moved);
  saveOrder(list);
}

/**
 * Where a card goes that is dragged to the height `y`: to the place of the card there, as the others make room for it.
 * Over the list that is the top, below it the end.
 * @param areas { top, bottom } of each card, from the top @param edge what is over it hides cards that were scrolled away
 */
export function placeAt(areas, from, y, edge) {
  if (y < edge) return 0;
  const up = areas.findIndex(area => area.bottom >= y);
  if (up >= 0 && up < from) return up;
  return Math.max(from, areas.findLastIndex(area => area.top <= y));
}
const cards = () => [...$$('#acctList .acct')];
const areaOf = element => element.getBoundingClientRect();
const placeOf = e => placeAt(cards().map(areaOf), dragFrom, e.clientY, areaOf($('#acctHead')).bottom);
function clearDrop() {
  for (const el of $$('#acctList .drop-before, #acctList .drop-after')) el.classList.remove('drop-before', 'drop-after');
}
// Ends a drag that changes nothing.
function putBack() {
  forgetDrawn();
  drawAccounts();
}

$('#acctList').addEventListener('dragstart', e => {
  const b = e.target.closest('.acct');
  if (!b) return;
  dragFrom = Number(b.dataset.i);
  orderThen = orderNow();
  b.classList.add('dragging');
  e.dataTransfer.effectAllowed = 'move';
  e.dataTransfer.setData('text/plain', b.dataset.i);
});
// The whole page takes the card: for the top it is let go over the list as often as on the first card.
document.addEventListener('dragover', e => {
  if (!isDragging()) return;
  e.preventDefault();
  const to = placeOf(e);
  clearDrop();
  if (to !== dragFrom) cards()[to].classList.add(to < dragFrom ? 'drop-before' : 'drop-after');
  if (e.clientY < areaOf($('#acctHead')).bottom) $('#acctList').parentElement.scrollTop = 0;     // so that the top is in sight
});
document.addEventListener('drop', e => {
  if (!isDragging()) return;
  e.preventDefault();
  const from = dragFrom, to = placeOf(e);
  clearDrop();
  dragFrom = null;
  const changed = orderThen !== orderNow();
  if (changed) toast('The accounts changed meanwhile: drag it again');
  if (changed || to === from) return putBack();
  moveAccount(from, to);
});
document.addEventListener('dragend', () => {
  clearDrop();
  if (!isDragging()) return;
  dragFrom = null;
  putBack();
});
