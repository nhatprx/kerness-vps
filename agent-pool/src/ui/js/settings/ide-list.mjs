// Settings, Connect: the IDEs on this computer, and pointing them at Agent Pool or back.

import { $, esc } from '../base/dom.mjs';
import { appendTerm, jobState, showOutput, termClear, termCmd, termExit } from '../base/command-output.mjs';
import { state } from '../base/pool-state.mjs';
import { api } from '../base/server-api.mjs';
import { toast } from '../base/toast.mjs';

const AGAIN_MS = 3000;
let found = null;   // the server's answer: { ides, supported, port, demo }
let again = null;   // while open windows are on their way
let changing = 0;   // connects and disconnects under way: the list is drawn when the last one is done

export function openIdes() {
  $('#ideList').innerHTML = '<div class="rempty">Looking for IDEs…</div>';
  load();
}
async function load() {
  try {
    found = await api('/api/ide');
  } catch (e) {
    $('#ideList').innerHTML = `<div class="rempty err">${esc(e.message)}</div>`;
    return;
  }
  if (changing) return;
  draw();
  follow();
}
/** While windows are on their way, looks for how far they are, and draws the list again when that changed. */
function follow() {
  clearTimeout(again);
  if ($('#ideList').offsetParent && found.ides.some(ide => ide.switching === 'waiting')) again = setTimeout(look, AGAIN_MS);
}
async function look() {
  const now = await api('/api/ide/switching').catch(() => null);
  if (changing) return;
  if (now && found.ides.some(ide => ide.switching !== (now[ide.id] ?? null))) load();
  else follow();
}

// A connected editor whose sign-in to Claude needs a hand. Connecting again settles both.
const SIGN_IN = {
  missing: { text: 'Not signed in to Claude here, so the chat asks for it', button: 'Skip sign-in' },
  unneeded: { text: 'Signed in to Claude here, but not using it', button: 'Use my sign-in' },
};
// Windows that were open when it was connected or disconnected. New chats are right at once.
const SWITCHING = {
  waiting: { look: '', text: 'New chats are ready. Windows with older ones reload when idle: text not sent yet is lost' },
  manual: { look: 'warn', text: 'New chats are ready. For older ones, reload the window once' },
};
/** Connected, but the extension could not be installed. Connecting again tries it once more. */
const missing = ide => ide.state === 'connected' && !ide.extension && ide.cli;
function buttons(ide) {
  const off = label => `<button data-ide-off="${ide.id}">${label}</button>`;
  const help = missing(ide) ? { button: 'Install Claude Code' } : SIGN_IN[ide.signIn];
  if (ide.state === 'connected') {
    return (help ? `<button class="primary" data-ide-on="${ide.id}">${help.button}</button>` : '') + off('Disconnect');
  }
  const connect = `<button class="primary" data-ide-on="${ide.id}" ${found.demo ? 'disabled' : ''}>Connect</button>`;
  return connect + (ide.restorable ? off('Restore') : '');
}
function note(ide) {
  if (ide.error) return `<span class="err">${esc(ide.error)}</span>`;
  const help = SIGN_IN[ide.signIn], open = SWITCHING[ide.switching];
  if (help && ide.switching !== 'waiting') return `<span class="warn">${help.text}</span>`;
  if (open) return `<span class="${open.look}">${open.text}</span>`;
  if (ide.extension) return `Claude Code ${esc(ide.extension)}`;
  if (missing(ide)) return '<span class="err">Claude Code could not be installed here</span>';
  return ide.cli ? 'Connect installs Claude Code' : 'Claude Code not installed';
}
function ideRow(ide) {
  const initials = ide.name.replace(/[^A-Za-z]/g, '').slice(0, 2);
  const tags = (ide.state === 'connected' ? '<span class="tag ok">connected</span>' : '')
    + (ide.running ? '<span class="tag">running</span>' : '');
  return `<div class="iderow" title="${esc(`Now: ${ide.current}`)}">
    <div class="av">${esc(initials)}</div>
    <div><b>${esc(ide.name)} ${tags}</b><small>${note(ide)}</small></div>
    <div class="acts">${buttons(ide)}</div>
  </div>`;
}
function draw() {
  const usable = (state?.accounts || []).some(a => !a.disabled && !a.mirrored);
  $('#ideWarn').innerHTML = found.demo || usable ? ''
    : '<div class="callout warn" style="margin:0 0 10px">Sign in to an account first.</div>';
  const none = `<div class="rempty" title="${esc(`Supported: ${found.supported.join(', ')}`)}">No IDE found</div>`;
  $('#ideList').innerHTML = found.ides.map(ideRow).join('') || none;
}

function report(title, lines, ok) {
  termClear();
  termCmd(title);
  appendTerm($('#term'), `${lines.join('\n')}\n`);
  termExit(ok ? 0 : 'failed');
  jobState(ok ? 'ok' : 'fail', title);
  if (!ok) showOutput();
}
function done(ide, connect, extension) {
  if (!connect) return `${ide.name} disconnected.`;
  if (!extension) return `${ide.name} is set up, but Claude Code could not be installed in it.`;
  return `${ide.name} connected.${ide.state === 'other' ? ' Disconnect puts back what it used before.' : ''}`;
}
async function change(button, ide, connect) {
  const action = connect ? 'connect' : 'disconnect', label = button.textContent;
  changing += 1;
  button.disabled = true;
  button.textContent = 'Restoring…';
  if (connect) button.textContent = ide.extension ? 'Connecting…' : 'Installing…';
  try {
    const { log, extension } = await api(`/api/ide/${action}`, { id: ide.id });
    report(`${action} ${ide.name}`, log, !connect || extension);
    toast(done(ide, connect, extension));
  } catch (e) {
    report(`${action} ${ide.name}`, [e.message], false);
  }
  button.textContent = label;
  button.disabled = false;
  changing -= 1;
  if (!changing) load();
}
$('#ideList').onclick = e => {
  const b = e.target.closest('[data-ide-on], [data-ide-off]');
  if (!b) return;
  const connect = 'ideOn' in b.dataset, ide = found.ides.find(x => x.id === (b.dataset.ideOn || b.dataset.ideOff));
  change(b, ide, connect);
};
