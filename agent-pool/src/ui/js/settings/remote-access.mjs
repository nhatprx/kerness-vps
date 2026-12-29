// Settings, Connect: reaching this pool from other computers through a Cloudflare tunnel.

import { $ } from '../base/dom.mjs';
import { loadOverview, state } from '../base/pool-state.mjs';
import { uiConfirm } from '../base/question-dialog.mjs';
import { api } from '../base/server-api.mjs';
import { copy, toast } from '../base/toast.mjs';
import { drawNewKey, dropNewKey, hasNewKey, showNewKey } from './device-key.mjs';
import { drawRemote } from './remote-view.mjs';

let remote = null, timer = null;

// The dot on the Connect tab.
function drawTabDot(r) {
  const tab = $('#settingsTabs [data-tab=connect]'), on = !!r?.enabled && !!r?.connected, wait = !!r?.enabled && !r?.connected;
  tab.classList.toggle('remote-on', on);
  tab.classList.toggle('remote-wait', wait);
  tab.title = 'Remote access: off';
  if (on) tab.title = `Remote access: on · ${r.hostname}`;
  if (wait) tab.title = `Remote access: connecting to Cloudflare…${r.error ? `\n${r.error}` : ''}`;
}
export const drawRemoteDot = () => drawTabDot(state.remote);

const isShown = () => $('#settingsModal').classList.contains('on') && !$('[data-panel=connect]').hidden;
export async function loadRemote() {
  try {
    remote = await api('/api/remote');
  } catch (e) {
    const box = document.createElement('div');
    box.className = 'callout warn';
    box.textContent = e.message;
    $('#rmStatus').replaceChildren(box);
    return;
  }
  drawTabDot(remote);
  drawRemote(remote, hasNewKey());
  drawNewKey(remote.hostname);
  clearTimeout(timer);
  const waiting = remote.busy || (remote.enabled && !remote.connected);
  if (isShown()) timer = setTimeout(loadRemote, waiting ? 1200 : 4000);
}

async function act(action, body = {}) {
  await api(`/api/remote/${action}`, body).catch(e => toast(e.message));
  loadRemote();
  loadOverview();
}
async function removeTunnel() {
  const message = `Devices stop working until you set up a tunnel again. The DNS record for ${remote.hostname || 'the address'} `
    + 'stays in Cloudflare; delete it there if you no longer need it. Device keys are kept.';
  if (await uiConfirm({ title: 'Remove the tunnel?', message, ok: 'Remove', danger: true })) act('remove');
}
async function revoke(name) {
  const message = 'That device stops working at once. Add it again to give it a new key.';
  if (!(await uiConfirm({ title: `Revoke ${name}?`, message, ok: 'Revoke', danger: true }))) return;
  try {
    await api('/api/remote/device-remove', { name });
    toast(`${name} revoked`);
  } catch (e) {
    toast(e.message);
  }
  dropNewKey(name);
  loadRemote();
}
async function addDevice() {
  const name = $('#rmDevName').value.trim(), weeklyUsd = $('#rmDevLimit').value.trim();
  if (!name) {
    toast('Enter a device name');
    return $('#rmDevName').focus();
  }
  $('#rmDevAdd').disabled = true;
  try {
    showNewKey(await api('/api/remote/device-add', { name, weeklyUsd }));
    $('#rmDevName').value = '';
    $('#rmDevLimit').value = '';
  } catch (e) {
    toast(e.message);
  }
  $('#rmDevAdd').disabled = false;
  loadRemote();
}

$('#remoteBox').addEventListener('click', e => {
  const action = e.target.closest('[data-rm]')?.dataset.rm;
  if (action === 'remove') return removeTunnel();
  if (action) return act(action);
  const device = e.target.closest('[data-rm-revoke]');
  if (device) return revoke(device.dataset.rmRevoke);
  const text = e.target.closest('[data-copy]');
  if (text) copy(text.dataset.copy);
});
$('#rmHostBtn').onclick = () => act('setup', { hostname: $('#rmHost').value });
$('#rmHost').addEventListener('keydown', e => { if (e.key === 'Enter') $('#rmHostBtn').click(); });
$('#rmSwitch').onchange = e => act(e.target.checked ? 'enable' : 'disable');
$('#rmDevAdd').onclick = addDevice;
$('#rmDevName').addEventListener('keydown', e => { if (e.key === 'Enter') $('#rmDevAdd').click(); });
