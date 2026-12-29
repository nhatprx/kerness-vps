// Which account is chosen, and redrawing the views that show accounts: the list and the details.
// Those two change each other, so neither imports the other: js/main.mjs adds both here.

import { keep, kept } from '../base/kept.mjs';
import { state } from '../base/pool-state.mjs';

const KEY = 'ap.selected';

export let selected = kept(KEY);
// Views put this in what they compare, so raising it makes them draw again even if nothing else changed.
export let drawRound = 0;

/** What tells an account from the others: a Claude and a Codex account may share a name. */
export const keyOf = a => a.id || a.name;
export const selectedAccount = () => state?.accounts.find(a => keyOf(a) === selected) || null;
export function choose(account) {
  selected = keyOf(account);
  keep(KEY, selected);
}
// Falls back to an account that exists, without remembering it for the next start.
export function chooseExisting() {
  if (selectedAccount()) return;
  const list = state.accounts;
  const first = list.find(a => a.live?.active) || list[0];
  selected = first ? keyOf(first) : null;
}

const views = [];
export const onAccounts = draw => views.push(draw);
export function drawAccounts() {
  for (const draw of views) draw();
}
export const forgetDrawn = () => { drawRound += 1; };
