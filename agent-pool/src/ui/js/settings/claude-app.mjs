// Settings, Connect: the Claude desktop app, and pointing it at Agent Pool or back.

import { $, esc } from '../base/dom.mjs';
import { uiConfirm } from '../base/question-dialog.mjs';
import { api } from '../base/server-api.mjs';
import { toast } from '../base/toast.mjs';

const ON = 'Turned on, unless you turned it off in Claude: import and export, web access, the built-in browser, Design and Slides, Auto mode, coordinated projects, '
  + 'the iOS Simulator, and desktop extensions you have installed.\n\n'
  + 'In Auto mode, which such projects start in, Claude decides itself what needs your approval, also in the browser on most sites '
  + 'you are signed in to. In every mode Claude may open any website, and its commands may reach it. The iOS Simulator runs apps outside the sandbox. The addresses of '
  + 'public sites in the browser are checked with Anthropic.\n\n'
  + 'You can turn each off in Claude: Developer, Configure Third-Party Inference.';
const ASK = 'Claude will open on Agent Pool, without a sign-in. Developer Mode is turned on for it. '
  + 'Your claude.ai chats are not shown there. They stay in your account, and Disconnect brings them back. New chats are kept on '
  + `this computer only.\n\n${ON}\n\n`
  + 'Not available there: Duet, voice, Claude in Chrome, SSH and cloud sessions, sharing, and your chats on the phone and the web.';
const UPDATE = `This adds what is new since you connected. What you turned off in Claude stays off.\n\n${ON}`;
let app = null;   // the server's answer: { installed, state, outdated, managed, error, demo }

function note() {
  if (app.error) return `<span class="err">${esc(app.error)}</span>`;
  if (app.managed) return 'Set up by your organization';
  if (!app.installed) return 'Not installed';
  if (app.state === 'connected') return app.outdated ? 'New features can be turned on' : 'Opens without a sign-in';
  return app.state === 'other' ? 'Uses another gateway' : 'Uses your claude.ai sign-in';
}
function draw() {
  const on = app.state === 'connected', off = app.demo || app.managed || !app.installed || app.error;
  const update = on && app.outdated && !off ? '<button class="primary" data-claude-app="connect">Update</button> ' : '';
  const button = on ? `${update}<button data-claude-app="disconnect">Disconnect</button>`
    : `<button class="primary" data-claude-app="connect" ${off ? 'disabled' : ''}>Connect</button>`;
  $('#claudeAppRow').innerHTML = `<div class="iderow">
    <div class="av">Cl</div>
    <div><b>Claude ${on ? '<span class="tag ok">connected</span>' : ''}</b><small>${note()}</small></div>
    <div class="acts">${button}</div>
  </div>`;
}
export async function openClaudeApp() {
  try {
    app = await api('/api/claude-app');
    draw();
  } catch (e) {
    $('#claudeAppRow').innerHTML = `<div class="rempty err">${esc(e.message)}</div>`;
  }
}

$('#claudeAppRow').onclick = async e => {
  const button = e.target.closest('[data-claude-app]');
  if (!button) return;
  const action = button.dataset.claudeApp, connect = action === 'connect';
  const update = connect && app.state === 'connected';
  const title = update ? 'Update the Claude app\'s settings?' : 'Connect the Claude app?';
  if (connect && !(await uiConfirm({ title, message: update ? UPDATE : ASK, ok: update ? 'Update' : 'Connect' }))) return;
  button.disabled = true;
  try {
    await api(`/api/claude-app/${action}`, {});
    toast(`Claude ${update ? 'updated' : connect ? 'connected' : 'disconnected'}. Quit it and open it again to apply.`);
  } catch (error) {
    toast(error.message);
  }
  openClaudeApp();
};
