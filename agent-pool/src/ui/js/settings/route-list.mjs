// Settings, Routes: which accounts serve which models. Routes are saved as they are added or removed.

import { $, $$, esc } from '../base/dom.mjs';
import { showOutput, termClear } from '../base/command-output.mjs';
import { loadOverview, state } from '../base/pool-state.mjs';
import { uiConfirm } from '../base/question-dialog.mjs';
import { execWait } from '../base/run-command.mjs';
import { toast } from '../base/toast.mjs';

const SHOWN = 3;   // account names of a route before "+N more"

function accountsText(names) {
  if (!names) return 'all accounts';
  const shown = names.slice(0, SHOWN).map(esc).join(', ');
  if (names.length <= SHOWN) return shown;
  return `${shown} <span class="more" title="${esc(names.join('\n'))}">+${names.length - SHOWN} more</span>`;
}
const routeRow = (r, i) => `
  <div class="route">
    <b>${esc(r.name)}</b>
    <div>${r.match.map(m => `<code>${esc(m)}</code>`).join('')}<div class="accs">${accountsText(r.accounts)}</div></div>
    <button class="ghost danger" data-rdel="${i}">Remove</button>
  </div>`;
function accountRow(a, on) {
  const name = esc(a.name), tier = a.tier ? `<span class="tag">${esc(a.tier)}</span>` : '';
  return `<label class="pick${a.disabled ? ' off' : ''}" data-name="${name}" title="${name}">
    <input type="checkbox" ${on ? 'checked' : ''}><span class="nm">${name}</span>${tier}</label>`;
}

const rows = () => [...$$('#rtChips .pick')];
const box = row => row.querySelector('input');
const picked = () => rows().filter(r => box(r).checked).map(r => r.dataset.name);
export function drawRoutes() {
  const routes = state?.settings?.routes || [], on = new Set(picked());
  $('#routeList').innerHTML = routes.map(routeRow).join('') || '<div class="rempty">No routes yet</div>';
  $('#rtChips').innerHTML = (state?.accounts || []).map(a => accountRow(a, on.has(a.name))).join('')
    + '<div class="picker-empty" id="rtEmpty" hidden>No account matches.</div>';
  filter();
  drawCount();
}
function filter() {
  const text = $('#rtSearch').value.trim().toLowerCase(), all = rows();
  for (const r of all) r.hidden = !!text && !r.dataset.name.toLowerCase().includes(text);
  $('#rtEmpty').hidden = all.some(r => !r.hidden);
}
function drawCount() {
  const n = picked().length;
  $('#rtCount').textContent = `${n} selected`;
  $('#rtHint').textContent = n ? '' : 'None selected = all accounts';
}
function tick(list, on) {
  for (const r of list) box(r).checked = on;
}

async function remove(button) {
  const r = state.settings.routes[Number(button.dataset.rdel)];
  const message = `Models matching ${r.match.join(', ')} will rotate across all accounts again.`;
  if (!(await uiConfirm({ title: 'Remove route', message, ok: 'Remove', danger: true }))) return;
  button.disabled = true;
  termClear();
  const code = await execWait(['route', 'rm', r.name]).catch(() => -1);
  await loadOverview();
  drawRoutes();
  if (code === 0) toast(`Route "${r.name}" removed`);
  else showOutput();
}
// The command for what is filled in. Throws with what is missing.
function addCommand(name) {
  const match = $('#rtMatch').value.split(',').map(x => x.trim()).filter(Boolean).join(','), accounts = picked();
  if (!name) throw new Error('Enter a route name');
  if (!match) throw new Error('Enter a model pattern');
  if (accounts.some(a => a.includes(','))) throw new Error('An account name contains a comma and cannot be used in a route');
  return ['route', 'add', name, '--match', match, ...(accounts.length ? ['--accounts', accounts.join(',')] : [])];
}
function clearForm() {
  for (const id of ['#rtName', '#rtMatch', '#rtSearch']) $(id).value = '';
  tick(rows(), false);
}
async function add() {
  const name = $('#rtName').value.trim();
  let args;
  try { args = addCommand(name); } catch (e) { return toast(e.message); }
  $('#rtAdd').disabled = true;
  termClear();
  const code = await execWait(args).catch(() => -1);
  $('#rtAdd').disabled = false;
  await loadOverview();
  if (code === 0) {
    clearForm();
    toast(`Route "${name}" added`);
  } else {
    showOutput();
  }
  drawRoutes();
}

$('#rtAdd').onclick = add;
$('#rtChips').onchange = drawCount;
$('#rtSearch').oninput = filter;
$('#rtAll').onclick = () => {
  tick(rows().filter(r => !r.hidden), true);
  drawCount();
};
$('#rtNone').onclick = () => {
  tick(rows(), false);
  drawCount();
};
$('#routeList').onclick = e => {
  const b = e.target.closest('[data-rdel]');
  if (b) remove(b);
};
