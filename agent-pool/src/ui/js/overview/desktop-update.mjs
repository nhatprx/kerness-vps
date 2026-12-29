// Desktop app only: the Update button, through the bridge in src/desktop/preload.cjs.

import { $ } from '../base/dom.mjs';
import { uiConfirm } from '../base/question-dialog.mjs';

const desktop = window.agentPoolDesktop || null;
let info = null;

function label(u) {
  if (u.status === 'available') return `Update to v${u.version}`;
  if (u.status === 'downloading') return u.progress == null ? 'Downloading…' : `Downloading ${u.progress}%`;
  if (u.status === 'ready') return u.manual ? 'Opening installer…' : 'Restarting…';
  return u.status === 'error' && u.version ? 'Update failed, retry' : null;
}
function hint(u) {
  if (u.status === 'error') return u.error || '';
  return u.status === 'available' ? 'A new version of Agent Pool is ready to install' : '';
}
function draw(u) {
  if (!u) return;
  info.update = u;
  const button = $('#btnUpdate'), text = label(u);
  button.hidden = !text;
  if (text) button.textContent = text;
  button.disabled = u.status === 'downloading' || u.status === 'ready';
  button.classList.toggle('err', u.status === 'error');
  button.title = hint(u);
}

const BY_HAND = 'Agent Pool is not running from Applications, so it cannot replace itself. '
  + 'The new version is downloaded and its installer opens: drag Agent Pool onto Applications. '
  + 'Agent Pool quits, and a proxy started here stops.';
const BY_ITSELF = 'The new version is downloaded, then Agent Pool restarts to install it. '
  + 'A proxy started here stops; start it again once the app is back.';
async function install() {
  const u = info?.update;
  if (!u) return;
  const message = u.manual ? BY_HAND : BY_ITSELF;
  if (!(await uiConfirm({ title: `Update to v${u.version}?`, message, code: u.notes || undefined, ok: 'Update' }))) return;
  draw((await desktop.installUpdate())?.update);
}

if (desktop) {
  desktop.info().then(i => {
    info = i;
    if (i) draw(i.update);
  });
  desktop.onUpdate(s => { if (info) draw(s.update); });
  $('#btnUpdate').onclick = install;
}
