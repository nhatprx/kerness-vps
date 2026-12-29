// The markup of remote access: the three steps, the state, the devices. `r` is the answer of /api/remote.

import { $, esc } from '../base/dom.mjs';
import { HOSTED } from '../base/hosted.mjs';
import { fmtAgo, fmtNum } from '../base/text-format.mjs';

const button = (action, label, off, look = 'primary', more = '') =>
  `<button class="${look}" data-rm="${action}" ${more} ${off ? 'disabled' : ''}>${label}</button>`;
const step = (n, done, title, note, actions) => `<div class="rm-n ${done ? 'done' : ''}">${done ? '✓' : n}</div>
  <div><b>${title}</b><small>${note}</small></div><div class="acts">${actions}</div>`;
const isBusy = r => !!r.busy || !!r.demo;
// VPS Control: there the tunnel belongs to the dashboard, which says only what the address is.
const isReady = r => (HOSTED ? !!r.hostname : !!(r.installed && r.signedIn && r.tunnel && r.hostname));

function drawInstall(r) {
  const title = 'title="Downloads the client from Cloudflare\'s GitHub releases into the app\'s data folder"';
  const label = r.busy === 'installing cloudflared' ? 'Downloading…' : 'Install';
  const action = r.installed ? '' : button('install', label, isBusy(r), 'primary', title);
  $('#rmStep1').innerHTML = step(1, r.installed, 'cloudflared', '', action);
}
function signInNote(r, signing) {
  if (r.signedIn) return '';
  if (!signing) return 'Needs a domain on Cloudflare';
  if (!r.loginUrl) return 'Opening the browser…';
  return `Choose your domain in the browser.
    <a href="${esc(r.loginUrl)}" target="_blank" rel="noopener noreferrer">Open again</a>`;
}
function signInAction(r, signing) {
  if (r.signedIn) return r.tunnel ? '' : button('signout', 'Sign out', isBusy(r), 'ghost');
  if (signing) return button('cancel', 'Cancel', false, '');
  return button('login', 'Sign in', isBusy(r) || !r.installed);
}
function drawSignIn(r) {
  const signing = r.busy === 'signing in to Cloudflare';
  $('#rmStep2').innerHTML = step(2, r.signedIn, 'Cloudflare account', signInNote(r, signing), signInAction(r, signing));
}
function drawAddress(r) {
  const number = $('#rmStep3 .rm-n'), off = isBusy(r) || !r.signedIn;
  number.className = `rm-n${r.hostname ? ' done' : ''}`;
  number.textContent = r.hostname ? '✓' : '3';
  $('#rmHostForm').hidden = !!r.hostname;
  $('#rmHostBtn').disabled = off;
  $('#rmHost').disabled = off;
  $('#rmHostBtn').textContent = r.busy === 'setting up the tunnel' ? 'Creating…' : 'Create tunnel';
  $('#rmHostNote').textContent = isReady(r) ? '' : r.hostname || '';
  const label = r.busy === 'removing the tunnel' ? 'Removing…' : 'Remove tunnel';
  $('#rmStep3Acts').innerHTML = r.tunnel ? button('remove', label, isBusy(r), 'danger') : '';
}

function drawStatus(r) {
  $('#rmWarn').innerHTML = r.error && !r.busy
    ? `<div class="callout warn" style="margin:0 0 10px">${esc(r.error)}</div>` : '';
  $('#rmSwitchWrap').hidden = !isReady(r);
  $('#rmSwitch').checked = !!r.enabled;
  $('#rmSwitch').disabled = isBusy(r);
  const url = esc(`https://${r.hostname}`), up = r.enabled && r.connected;
  let words = 'Off';
  if (r.enabled) words = r.connected ? 'On' : 'Connecting to Cloudflare…';
  $('#rmStatus').innerHTML = !isReady(r) ? '' : `<div class="rm-status"><span class="statusdot ${up ? 'up' : ''}"></span>
    <span>${words} · <code>${url}</code></span>
    <span class="spacer"></span><button class="ghost" data-copy="${url}">Copy address</button></div>`;
}

function deviceNote(d) {
  const facts = [d.lastUsed ? `used ${fmtAgo(Date.parse(d.lastUsed))}` : 'not used yet'];
  if (d.requests != null) facts.push(`${fmtNum(d.requests)} requests · ${fmtNum(d.tokens)} tokens`);
  if (d.weeklyUsd != null) facts.push(`limit $${d.weeklyUsd}/week${d.spentUsd != null ? ` · spent $${d.spentUsd}` : ''}`);
  return facts.join(' · ');
}
function drawDevices(r, hasNewKey) {
  // Devices only make sense once the tunnel is set up.
  $('#rmDevSect').hidden = !HOSTED && !isReady(r) && !r.devices.length && !hasNewKey;
  $('#rmDevAdd').disabled = !!r.demo;
  const row = d => `<div class="rm-dev"><div><b>${esc(d.name)}</b><small>${esc(deviceNote(d))}</small></div>
    <div><button class="danger" data-rm-revoke="${esc(d.name)}" ${r.demo ? 'disabled' : ''}>Revoke</button></div></div>`;
  $('#rmDevices').innerHTML = r.devices.map(row).join('') || '<div class="rempty">No devices yet</div>';
}
function drawLog(r) {
  const log = $('#rmLog'), atEnd = log.scrollTop + log.clientHeight >= log.scrollHeight - 4;
  log.textContent = r.log || '';
  $('#rmLogBox').hidden = !r.log;
  if (atEnd) log.scrollTop = log.scrollHeight;
}

export function drawRemote(r, hasNewKey) {
  drawStatus(r);
  drawInstall(r);
  drawSignIn(r);
  // Steps 1 and 2 are done for good once the tunnel is set up.
  $('#rmStep1').hidden = isReady(r);
  $('#rmStep2').hidden = isReady(r);
  drawAddress(r);
  drawDevices(r, hasNewKey);
  drawLog(r);
}
