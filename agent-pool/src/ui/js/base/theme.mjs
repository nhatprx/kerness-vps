// The theme: light, dark, or the same as the computer. Chosen in Settings, and remembered.

import { $, $$ } from './dom.mjs';
import { keep, kept } from './kept.mjs';

const KEY = 'ap.theme';   // also read by first-theme.js, before the first paint
const systemIsLight = matchMedia('(prefers-color-scheme: light)');

function remembered() {
  const value = kept(KEY);
  return value === 'light' || value === 'dark' ? value : 'system';
}
let choice = remembered();

function apply() {
  const system = systemIsLight.matches ? 'light' : 'dark';
  document.documentElement.dataset.theme = choice === 'system' ? system : choice;
  for (const b of $$('#themes button')) {
    b.classList.toggle('on', b.dataset.choice === choice);
    b.setAttribute('aria-pressed', b.dataset.choice === choice);
  }
}
/** Shows the choice in the page and, in the desktop app, in its window: the title bar and the dialogs of the system. */
function show() {
  apply();
  window.agentPoolDesktop?.setTheme(choice);
}

$('#themes').onclick = e => {
  const b = e.target.closest('button');
  if (!b) return;
  choice = b.dataset.choice;
  keep(KEY, choice === 'system' ? null : choice);
  show();
};
systemIsLight.addEventListener('change', apply);
// Chosen in another tab. Without a key, all of the storage was cleared.
window.addEventListener('storage', ({ key }) => {
  if (key !== KEY && key !== null) return;
  choice = remembered();
  show();
});
show();
