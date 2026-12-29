// Starting and stopping the proxy with the button in the header, and following its log.

import { $ } from '../base/dom.mjs';
import { appendTerm, jobState, showOutput, termClear, termCmd, termExit } from '../base/command-output.mjs';
import { HOSTED } from '../base/hosted.mjs';
import { loadOverview, state } from '../base/pool-state.mjs';
import { uiConfirm } from '../base/question-dialog.mjs';
import { api, proxyStream } from '../base/server-api.mjs';
import { toast } from '../base/toast.mjs';

const LOG_KEPT = 20000;
let log = '';
export function followProxy() {
  const stream = proxyStream();
  stream.onmessage = ev => {
    const m = JSON.parse(ev.data);
    if (m.t) log = (log + m.t).slice(-LOG_KEPT);
  };
  stream.onerror = () => {
    stream.close();
    setTimeout(followProxy, 3000);
  };
}

// Waits for a started proxy to answer. If it does not, its log is shown.
async function waitForProxy() {
  for (let i = 0; i < 10; i++) {
    await new Promise(r => setTimeout(r, 1000));
    await loadOverview();
    if (state?.up) return toast('The proxy is running');
    if (!state?.managed) break; // it has already exited
  }
  termClear();
  termCmd('start proxy');
  appendTerm($('#term'), `${log}\n`);
  termExit('the proxy does not answer');
  jobState('fail', 'Start proxy');
  showOutput();
}
async function startProxy() {
  try { await api('/api/proxy/start', {}); } catch (e) { return toast(e.message); }
  toast('Starting the proxy…');
  await waitForProxy();
}
// VPS Control: there it is turned on again by itself, unless it was turned off here.
const STOP = {
  title: 'Stop the proxy?',
  message: 'Claude Code and Codex sessions using Agent Pool will lose their connection.'
    + (HOSTED ? ' It stays off, also after a restart, until you start it again.' : ''),
  ok: 'Stop proxy',
  danger: true,
};
async function stopProxy() {
  if (!(await uiConfirm(STOP))) return;
  await api('/api/proxy/stop', {}).catch(e => toast(e.message));
  setTimeout(loadOverview, 1500);
}
$('#btnProxy').onclick = () => (state?.managed ? stopProxy() : startProxy());
