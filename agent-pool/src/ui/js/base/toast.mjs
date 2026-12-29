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

// VPS Control: a browser gives its clipboard only to pages on https or localhost, so on http://10.213.77.1 the old way is used.
async function toClipboard(text) {
  if (navigator.clipboard) return navigator.clipboard.writeText(text);
  const box = document.createElement('textarea'), before = document.activeElement;
  box.value = text;
  box.readOnly = true;                      // no keyboard on a phone
  box.style.cssText = 'position: fixed; opacity: 0';
  document.body.append(box);
  box.select();
  const done = document.execCommand('copy');
  box.remove();
  before?.focus();
  if (!done) throw new Error('refused');
}
export function copy(text) {
  toClipboard(text).then(() => toast('Copied'), () => toast('Could not copy'));
}
