// The output dialog: what a command printed, collected in #term and shown when there is something to read or answer.

import { $, esc, linkify } from './dom.mjs';
import { stripAnsi } from './text-format.mjs';

export const termClear = () => { $('#term').textContent = ''; };

export function showOutput() {
  $('#outModal').classList.add('on');
  $('#backdrop').classList.add('on');
}
export function hideOutput() {
  $('#outModal').classList.remove('on');
  $('#backdrop').classList.remove('on');
}

export function termCmd(label) {
  const el = $('#term');
  el.insertAdjacentHTML('beforeend', `<span class="tc">${esc(label)}</span>`);
  el.scrollTop = el.scrollHeight;
}
// `code` is an exit code, or words when there is none.
export function termExit(code) {
  const el = $('#term'), last = el.lastChild;
  if (last && last.nodeType === Node.TEXT_NODE && !/\n$/.test(last.data)) el.insertAdjacentText('beforeend', '\n');
  const failed = typeof code === 'number' ? `exit ${code}` : esc(code);
  const line = code === 0 ? '<span class="tx ok">✓ done</span>\n' : `<span class="tx fail">✗ ${failed}</span>\n`;
  el.insertAdjacentHTML('beforeend', line);
  el.scrollTop = el.scrollHeight;
}
export function termNote(text) {
  $('#term').insertAdjacentHTML('beforeend', `<span class="tn">${esc(text)}</span>\n`);
}
// Follows the end of the text, unless the reader has scrolled up.
export function appendTerm(el, text) {
  const atBottom = el.scrollTop + el.clientHeight >= el.scrollHeight - 30;
  el.insertAdjacentHTML('beforeend', linkify(stripAnsi(text)));
  if (atBottom) el.scrollTop = el.scrollHeight;
}

const STATES = { run: 'running', ok: 'done', fail: 'failed' };
export function jobState(kind, title) {
  if (title != null) $('#jobCmd').textContent = title;
  const badge = $('#jobState');
  badge.hidden = !kind;
  badge.className = `badge ${kind || ''}`;
  badge.textContent = STATES[kind] || '';
}
