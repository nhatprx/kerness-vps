// The key of a device that was just added: shown once, with the settings to paste on that device.

import { $, esc } from '../base/dom.mjs';
import { HOSTED } from '../base/hosted.mjs';
import { copy } from '../base/toast.mjs';

let device = null, tab = 'vscode', url = '';   // { name, key }; the kind of settings; the address of the pool

// VPS Control: where the device is decides how it reaches the pool. A name of its own is only there once it was given one.
const WAYS = {
  connect: { label: 'Computer with vps-connect', url: () => 'http://localhost:8789' },
  vps: { label: 'Terminal of the VPS', url: () => 'http://127.0.0.1:3466' },
  project: { label: 'Project that uses Agent Pool', url: () => 'http://localhost:3466' },
  name: { label: 'Any other device', url: hostname => hostname && `https://${hostname}` },
};
let way = 'connect', ways = {};      // the one chosen; the address of each that can be used

const VSCODE = key => `"claudeCode.environmentVariables": [
  { "name": "ANTHROPIC_BASE_URL", "value": "${url}" },
  { "name": "ANTHROPIC_API_KEY", "value": "${key}" }
]`;
const CLAUDE = key => JSON.stringify({ env: { ANTHROPIC_BASE_URL: url, ANTHROPIC_API_KEY: key } }, null, 2);
const CODEX = key => `model_provider = "agentpool"

[model_providers.agentpool]
name = "Agent Pool"
base_url = "${url}/backend-api/codex"
wire_api = "responses"
http_headers = { "x-api-key" = "${key}" }`;

const KINDS = {
  vscode: { label: 'VS Code', where: 'VS Code or Cursor user settings.json, then reload the window', text: VSCODE },
  claude: { label: 'Claude CLI', where: 'Merge into ~/.claude/settings.json. Answer Yes if asked to use the API key', text: CLAUDE },
  codex: { label: 'Codex CLI', where: '~/.codex/config.toml, model_provider line at the top', text: CODEX },
};

export const hasNewKey = () => !!device;
export function showNewKey(added) {
  device = added;
  tab = 'vscode';
}
export function dropNewKey(name) {
  if (device?.name === name) device = null;
}
export function drawNewKey(hostname) {
  url = hostname ? `https://${hostname}` : 'https://<your address>';
  if (HOSTED) {
    ways = Object.fromEntries(Object.entries(WAYS).map(([id, w]) => [id, w.url(hostname)]).filter(([, address]) => address));
    if (!ways[way]) way = 'connect';
  }
  draw();
}

const tabButton = ([id, kind]) => `<button data-rm-tab="${id}" class="${id === tab ? 'on' : ''}">${kind.label}</button>`;
const wayButton = id => `<button data-rm-way="${id}" class="${id === way ? 'on' : ''}">${WAYS[id].label}</button>`;
function draw() {
  if (HOSTED) url = ways[way];
  const box = $('#rmNewKey');
  box.hidden = !device;
  box.innerHTML = '';
  if (!device) return;
  box.innerHTML = `<div class="rm-key">
    <b>${esc(device.name)}</b> added. Copy this now, it is shown only once.
    ${HOSTED ? `<div class="seg ways" role="tablist">${Object.keys(ways).map(wayButton).join('')}</div>` : ''}
    <div class="seg" role="tablist">${Object.entries(KINDS).map(tabButton).join('')}</div>
    <pre>${esc(KINDS[tab].text(device.key))}</pre>
    <small>${esc(KINDS[tab].where)}</small>
    <div class="rm-row"><button class="primary" data-copy-snip>Copy</button>
      <button class="ghost" data-copy="${esc(device.key)}">Copy key only</button>
      <span class="spacer"></span><button class="ghost" data-rm-done>Done</button></div>
  </div>`;
}

$('#rmNewKey').addEventListener('click', e => {
  const pick = e.target.closest('[data-rm-tab]'), where = e.target.closest('[data-rm-way]');
  if (e.target.closest('[data-copy-snip]')) copy(KINDS[tab].text(device.key));
  if (e.target.closest('[data-rm-done]')) device = null;
  else if (pick) tab = pick.dataset.rmTab;
  else if (where) way = where.dataset.rmWay;
  else return;
  draw();
});
