// The Settings page: opening and closing it, its tabs, and Save.

import { $, $$ } from '../base/dom.mjs';
import { jobState, showOutput, termClear } from '../base/command-output.mjs';
import { HOSTED } from '../base/hosted.mjs';
import { loadOverview } from '../base/pool-state.mjs';
import { execWait } from '../base/run-command.mjs';
import { toast } from '../base/toast.mjs';
import { closeDetails } from '../accounts/account-details.mjs';
import { addAccountOpen, closeAddAccount } from '../accounts/add-account.mjs';
import { openClaudeApp } from './claude-app.mjs';
import { drawProxyWarning } from './cli-commands.mjs';
import { openIdes } from './ide-list.mjs';
import { loadRemote } from './remote-access.mjs';
import { fillRotation, rotationCommands } from './rotation-form.mjs';
import { drawRoutes } from './route-list.mjs';
import { loadRules, rulesChanged, saveRules } from './rule-files.mjs';
import { checkStop, saveStop, stopChanged } from './stop-accounts.mjs';
import { openTelegram } from './telegram-page.mjs';

const isOpen = () => $('#settingsModal').classList.contains('on');
export const closeSettings = () => $('#settingsModal').classList.remove('on');

const ON_SHOW = {
  connect() {
    drawProxyWarning();   // the first overview may not have arrived yet
    if (!HOSTED) {               // VPS Control: those are on other computers
      openIdes();
      openClaudeApp();
    }
    loadRemote();
  },
  telegram: openTelegram,
};
function showTab(name) {
  for (const b of $$('#settingsTabs button')) b.classList.toggle('on', b.dataset.tab === name);
  for (const p of $$('#settingsModal .spanel')) p.hidden = p.dataset.panel !== name;
  $('#settingsModal .drawer-body').scrollTop = 0;
  ON_SHOW[name]?.();
  // Routes save as they are added or removed; Save belongs to the rotation tab only.
  $('#settingsModal .drawer-foot').hidden = name !== 'rotation';
}
function openSettings() {
  showTab('rotation');
  fillRotation();
  drawRoutes();
  loadRules();
  closeDetails();
  $('#settingsModal').classList.add('on');
}

function saving(on) {
  $('#btnSaveSettings').disabled = on;
  $('#btnSaveSettings').textContent = on ? 'Saving…' : 'Save';
}
// Returns how many commands failed; their output is in the dialog.
async function runAll(commands) {
  termClear();
  let failed = 0;
  for (const args of commands) {
    if (await execWait(args).catch(() => -1) !== 0) failed++;
  }
  return failed;
}
async function save() {
  let commands;
  try {
    commands = await rotationCommands();
    checkStop();
  } catch (e) {
    return toast(e.message);
  }
  if (!commands.length && !rulesChanged() && !stopChanged()) {
    closeSettings();
    return toast('No changes');
  }
  saving(true);
  try {
    if (rulesChanged()) await saveRules();
    if (stopChanged()) await saveStop();
  } catch (e) {
    saving(false);
    return toast(e.message);
  }
  const failed = await runAll(commands);
  saving(false);
  await loadOverview();
  if (failed) {
    jobState('fail', `${failed} setting(s) failed`);
    return showOutput();
  }
  toast('Saved');
  closeSettings();
}

$('#btnSaveSettings').onclick = save;
$('#settingsModal [data-close]').onclick = closeSettings;
$('#settingsTabs').onclick = e => {
  const b = e.target.closest('button[data-tab]');
  if (b) showTab(b.dataset.tab);
};
$('#btnSettings').onclick = () => {
  if (addAccountOpen()) {
    closeAddAccount();
    if (isOpen()) return;
  }
  if (isOpen()) closeSettings();
  else openSettings();
};
