// Connects the views to the shared state and starts the page. The only module that knows all of them.

import { $ } from './base/dom.mjs';
import { loadOverview, onOverview } from './base/pool-state.mjs';
import { closeOutput } from './base/run-command.mjs';
import './base/theme.mjs';
import { drawActivity } from './overview/activity-chart.mjs';
import './overview/desktop-update.mjs';
import { drawHeader } from './overview/header.mjs';
import { showLastTab } from './overview/main-tabs.mjs';
import { drawOverview } from './overview/overview-page.mjs';
import { followProxy } from './overview/proxy-power.mjs';
import './accounts/account-actions.mjs';
import { closeDetails, detailsOpen, drawDetails } from './accounts/account-details.mjs';
import { drawAccountList } from './accounts/account-list.mjs';
import { addAccountOpen, closeAddAccount, openAddAccount } from './accounts/add-account.mjs';
import { drawAccounts, onAccounts } from './accounts/chosen-account.mjs';
import { drawProxyWarning } from './settings/cli-commands.mjs';
import { drawRemoteDot } from './settings/remote-access.mjs';
import { drawEarly } from './settings/early-windows.mjs';
import { closeSettings } from './settings/settings-page.mjs';

const REFRESH_MS = 5000;

for (const draw of [drawAccountList, drawDetails]) onAccounts(draw);
for (const draw of [drawHeader, drawRemoteDot, drawProxyWarning, drawOverview, drawActivity, drawAccounts, drawEarly]) onOverview(draw);

// Closes what lies on top: a dialog first, then the page below it.
function closeTop() {
  if ($('#outModal').classList.contains('on')) closeOutput();
  else if (addAccountOpen()) closeAddAccount();
  else if (detailsOpen()) closeDetails();
  else closeSettings();
}
$('#backdrop').onclick = closeTop;
document.addEventListener('keydown', e => { if (e.key === 'Escape') closeTop(); });

if (location.hash === '#add') openAddAccount();
showLastTab();
followProxy();
loadOverview();
setInterval(loadOverview, REFRESH_MS);
