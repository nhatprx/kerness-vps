// The short message at the bottom, and copying, which reports through it.

import { $ } from './dom.mjs';

let timer = null;
export function toast(message) {
  const box = $('#toast');
  box.textContent = message;
  box.classList.add('show');
  clearTimeout(timer);
  timer = setTimeout(() => box.classList.remove('show'), 5000);
}

export function copy(text) {
  navigator.clipboard.writeText(text).then(() => toast('Copied'), () => toast('Could not copy'));
}
