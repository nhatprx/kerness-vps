// The two main tabs, Overview and Accounts. The last one is remembered.

import { $, $$ } from '../base/dom.mjs';
import { keep, kept } from '../base/kept.mjs';

const KEY = 'ap.main';

function showTab(name) {
  for (const b of $$('.maintabs button')) {
    b.classList.toggle('on', b.dataset.m === name);
    b.setAttribute('aria-selected', b.dataset.m === name);
  }
  $('#tabOverview').hidden = name !== 'overview';
  $('#tabAccounts').hidden = name !== 'accounts';
  keep(KEY, name);
}
export const showLastTab = () => showTab(kept(KEY) === 'accounts' ? 'accounts' : 'overview');

$('.maintabs').addEventListener('click', e => {
  const b = e.target.closest('button');
  if (b) showTab(b.dataset.m);
});
