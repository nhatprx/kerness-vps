// Settings, Rotation: the Markdown files with rules, edited as a list and stored with Save.

import { $, esc } from '../base/dom.mjs';
import { uiConfirm } from '../base/question-dialog.mjs';
import { api } from '../base/server-api.mjs';
import { fmtSize } from '../base/text-format.mjs';
import { toast } from '../base/toast.mjs';

let stored = null, files = [];   // the server's answer; the list as it is edited

function accept(answer) {
  stored = answer;
  files = answer.files.slice();
  draw();
}
export async function loadRules() {
  stored = null;
  files = [];
  draw();
  try { accept(await api('/api/rules')); } catch (e) { toast(`Could not load the rules: ${e.message}`); }
}
const content = list => JSON.stringify(list.map(f => [f.name, f.text]));
export const rulesChanged = () => !!stored && !stored.readOnly && content(files) !== content(stored.files);
export const saveRules = async () => accept(await api('/api/rules', { files }));

const CROSS = `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round">
  <path d="M6 6l12 12M18 6L6 18"/></svg>`;
function fileRow(f, i) {
  const name = esc(f.name);
  return `<div class="rfile"><button class="nm" data-rview="${i}" title="View ${name}">${name}</button><small>${fmtSize(f.text)}</small>
    <button class="ghost iconbtn" data-rdrop="${i}" title="Remove" aria-label="Remove ${name}">${CROSS}</button></div>`;
}
function draw() {
  $('#rulesAdd').disabled = !stored || stored.readOnly;
  $('#rulesAdd').title = stored?.readOnly ? 'Rules are disabled in demo mode' : '';
  $('#rulesList').innerHTML = files.map(fileRow).join('') || '<div class="rempty">No rule files yet</div>';
}

// The text of a file that can be a rule, or null.
async function readRule(file) {
  const text = file.size > stored.maxBytes ? null : await file.text().catch(() => null);
  return text?.trim() && !text.includes('\0') ? text : null;
}
$('#rulesAdd').onclick = () => $('#rulesFiles').click();
$('#rulesFiles').onchange = async e => {
  const picked = [...e.target.files], skipped = [];
  e.target.value = '';   // so the same file can be picked again
  for (const file of picked) {
    const text = await readRule(file), at = files.findIndex(f => f.name === file.name);
    if (text == null) skipped.push(file.name);
    else files.splice(at < 0 ? files.length : at, 1, { name: file.name, text });
  }
  draw();
  if (skipped.length) toast(`Not added (empty, not text, or over ${stored.maxBytes / 1024} KB): ${skipped.join(', ')}`);
};
$('#rulesList').onclick = e => {
  const view = e.target.closest('[data-rview]'), drop = e.target.closest('[data-rdrop]');
  if (view) {
    const f = files[Number(view.dataset.rview)];
    uiConfirm({ title: f.name, code: f.text, cancel: 'Close' });
  }
  if (!drop) return;
  files.splice(Number(drop.dataset.rdrop), 1);
  draw();
};
