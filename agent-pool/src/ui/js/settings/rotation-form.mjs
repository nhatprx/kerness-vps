// Settings, Rotation: the form, and the commands that make its changes.

import { $ } from '../base/dom.mjs';
import { state } from '../base/pool-state.mjs';
import { earlyCommands, fillEarly } from './early-windows.mjs';
import { fillStop } from './stop-accounts.mjs';

let before = null;   // the form as it was opened

function drawDependent() {
  $('#distScoring').hidden = $('#dist').value !== 'adaptive';
  $('#probe').disabled = !$('#probeOn').checked;
}
function read() {
  const text = id => $(id).value.trim();
  return {
    threshold: text('#thr'),
    distribute: $('#dist').value,
    scoring: $('#distScoring').value,
    expiry: $('#expiry').checked,
    probe: $('#probeOn').checked ? (text('#probe') || '300') : '0',
  };
}
export function fillRotation() {
  const now = state?.settings || {};
  $('#thr').value = now.threshold ?? 98;
  $('#dist').value = now.distribute || 'off';
  $('#distScoring').value = now.scoring || 'burndown';
  $('#expiry').checked = !!now.expiry;
  $('#probeOn').checked = now.probe > 0;
  $('#probe').value = now.probe > 0 ? now.probe : 300;
  drawDependent();
  before = read();
  fillStop(now.stop);
  fillEarly(now);
}

function distributeCommand(now) {
  return now.distribute === 'adaptive' ? ['distribute', 'adaptive', '--scoring', now.scoring] : ['distribute', now.distribute];
}
// One command for each thing that changed. Throws with what to correct.
export async function rotationCommands() {
  const now = read(), commands = [], changed = key => now[key] !== before[key];
  if (changed('threshold')) {
    const n = Number(now.threshold);
    if (!(n >= 1 && n <= 100)) throw new Error('Threshold must be between 1 and 100');
    commands.push(['threshold', now.threshold]);
  }
  if (changed('distribute') || (now.distribute === 'adaptive' && changed('scoring'))) commands.push(distributeCommand(now));
  if (changed('expiry')) commands.push(['expiry', now.expiry ? 'on' : 'off']);
  if (changed('probe')) {
    if (now.probe !== '0' && !(Number(now.probe) > 0)) throw new Error('Invalid quota refresh interval');
    commands.push(['probe', now.probe === '0' ? 'off' : now.probe]);
  }
  return [...commands, ...await earlyCommands()];
}

for (const id of ['#dist', '#probeOn']) $(id).addEventListener('change', drawDependent);
