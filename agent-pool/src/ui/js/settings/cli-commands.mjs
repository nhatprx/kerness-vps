// Settings, Connect: copying the commands that open Claude Code and Codex through Agent Pool.

import { $ } from '../base/dom.mjs';
import { state } from '../base/pool-state.mjs';
import { toast } from '../base/toast.mjs';

const timers = new Map();
function showCopied(button) {
  button.textContent = 'Copied';
  button.classList.add('copied');
  clearTimeout(timers.get(button));
  timers.set(button, setTimeout(() => {
    button.textContent = 'Copy command';
    button.classList.remove('copied');
  }, 2000));
}
function copyCommand(button, more) {
  if (!state) return;
  navigator.clipboard.writeText(state.runLine + more).then(() => showCopied(button), () => toast('Could not copy'));
}
$('#copyRun').onclick = e => copyCommand(e.currentTarget, '');
$('#copyRunCodex').onclick = e => copyCommand(e.currentTarget, ' --codex');

// The header's power button works while Settings is open, so the warning follows the proxy.
export const drawProxyWarning = () => { $('#connectWarn').hidden = !!state?.up; };
