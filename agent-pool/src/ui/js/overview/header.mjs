// The bar at the top: whether the proxy runs, which config is used, keeping the computer awake.

import { $ } from '../base/dom.mjs';
import { loadOverview, state } from '../base/pool-state.mjs';
import { api } from '../base/server-api.mjs';
import { toast } from '../base/toast.mjs';

function powerLabel() {
  if (state.demo) return 'Demo mode: no proxy';
  if (state.managed) return 'Stop proxy';
  return state.up ? 'Proxy running outside the UI' : 'Start proxy';
}
function awakeTitle({ wanted, active }) {
  if (!wanted) return 'Keep the computer awake while the proxy runs';
  if (active) return 'Keeping the computer awake (the screen may turn off). Click to stop';
  return 'Keep awake is on: it starts when the proxy runs. Click to turn off';
}
function drawProxy() {
  const { up, port, managed } = state;
  const text = up ? `proxy running · :${port}${managed ? '' : ' (outside the UI)'}` : `proxy off · :${port}`;
  $('#proxyPill').classList.toggle('up', up);
  $('#proxyPill').title = text;
  $('#proxyPill').setAttribute('aria-label', text);
  const power = $('#btnProxy'), label = powerLabel();
  power.title = label;
  power.setAttribute('aria-label', label);
  power.classList.toggle('power-on', up);
  power.disabled = up && !managed;
}
function drawAwake() {
  const awake = state.awake || {}, button = $('#btnAwake');
  button.hidden = !awake.supported;
  button.classList.toggle('power-on', !!awake.wanted);
  button.setAttribute('aria-pressed', !!awake.wanted);
  button.title = awakeTitle(awake);
}
export function drawHeader() {
  drawProxy();
  drawAwake();
  $('#isoInfo').title = `Config: ${state.configPath}\nProxy port: ${state.port}`;
  $('#isoInfo').textContent = `own config · :${state.port}`;
  $('#demoBadge').hidden = !state.demo;
}

function awakeResult(on) {
  if (!on) return 'The computer may sleep again';
  if (state.awake.active) return 'The computer stays awake while the proxy runs';
  return 'The computer will stay awake once the proxy runs';
}
$('#btnAwake').onclick = async () => {
  const on = !state?.awake?.wanted;
  try { await api('/api/awake', { on }); } catch (e) { return toast(e.message); }
  await loadOverview();
  toast(awakeResult(on));
};
