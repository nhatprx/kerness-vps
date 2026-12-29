#!/usr/bin/env node
// Agent Pool: web UI over the proxy engine in ../../engine (vendored teamclaude), isolated from any other teamclaude on this computer (port 3456).
//
// Isolation:
//   - every teamclaude process started here gets TEAMCLAUDE_CONFIG / TEAMROUTER_CONFIG
//     pointing at data/agent-pool.json (state, certs, usage db, local AI sit beside it),
//     so ~/.config/teamclaude.json is never read or written;
//   - the proxy listens on its own port (TC_PORT, default 3466), never 3456;
//   - commands that write outside this folder (run, update, service install/uninstall,
//     alias/codex-config --install, callback, attach, ...) are refused.
// Node built-ins only. Listens on 127.0.0.1 and requires a per-launch token.
//
// This file makes the parts, joins them and starts them. What each part does is in its own module.

import { once } from 'node:events';
import { createAccountOrder } from './account-order.mjs';
import { createAccountViews } from './account-views.mjs';
import { createActivity } from './activity.mjs';
import { accountRoutes } from './api/accounts.mjs';
import { commandRoutes } from './api/commands.mjs';
import { connectRoutes } from './api/connect.mjs';
import { proxyRoutes } from './api/proxy.mjs';
import { remoteRoutes } from './api/remote.mjs';
import { telegramRoutes } from './api/telegram.mjs';
import { createAppSettings } from './app-settings.mjs';
import { createAwake } from './awake.mjs';
import { checkArgs } from './command-policy.mjs';
import { childEnv, loadEngine } from './engine.mjs';
import {
  CONFIG_PATH, DATA_DIR, DEMO, ENGINE, HOSTED, PAGE_SOCKET, PROXY_PORT, SHARE_SOCKET, UI_PORT, checkEnvironment,
} from './environment.mjs';
import { createKeeper, listenOn } from './hosted.mjs';
import { createHttpServer } from './http-server.mjs';
import { createClaudeApp } from './claude-app.mjs';
import { createIde } from './ide.mjs';
import { createJobs, runCapture } from './jobs.mjs';
import { createOverview } from './overview.mjs';
import { createPoolActions } from './pool-actions.mjs';
import { closeProxy, configuredPort, ensureConfig, readConfig } from './pool-config.mjs';
import { createProxyProcess } from './proxy-process.mjs';
import { portOpen, proxyStatus } from './proxy-status.mjs';
import { createRemote } from './remote.mjs';
import { createRules } from './rules.mjs';
import { createSettingsView } from './settings-view.mjs';
import { CannotStart, onShutdown, startUp, tellApp } from './shutdown.mjs';
import { sampleActivity, watchQuota } from './status-watch.mjs';
import { createTelegramService } from './telegram-service.mjs';

checkEnvironment();
const engine = await loadEngine();
const views = createAccountViews(engine), settingsView = createSettingsView(engine);

const settings = createAppSettings();
const awake = createAwake();
const syncAwake = () => awake.set(settings.current.keepAwake && proxy.running);
const proxy = createProxyProcess({ onChange: syncAwake });
const jobs = createJobs();
const rules = createRules({ dataDir: DATA_DIR, readOnly: DEMO });
const proxyPort = async () => (await configuredPort()) ?? PROXY_PORT;
const ide = createIde({ dataDir: DATA_DIR, port: proxyPort, switching: id => windows.state(id) });
const claudeApp = createClaudeApp({ dataDir: DATA_DIR, port: proxyPort });
const { telegram, chats, tap, hook, deliver, windows, close: closeTelegram } = createTelegramService({
  ide, overview: () => overview(), pool: () => actions,      // made below, asked for only when a message comes
});
// Remote access for the user's other devices, over a Cloudflare Tunnel (see remote.mjs).
const remote = createRemote({
  dataDir: DATA_DIR, engineDir: ENGINE, childEnv, demo: DEMO, readConfig, tap, socket: SHARE_SOCKET,
  proxyPort: async () => (await configuredPort()) ?? null,
  getStatus: async () => proxyStatus(await readConfig()),
});
const order = createAccountOrder({ settings, views, settingsView, edit: remote });
const activity = createActivity();
const overview = createOverview({ proxy, settings, settingsView, views, awake, remote, activity });
// VPS Control: on a server nobody is there to turn the proxy on.
const keeper = HOSTED ? createKeeper({ proxy, settings, hasAccounts: async () => !DEMO && !!(await readConfig())?.accounts?.length }) : null;
const actions = createPoolActions({
  overview, remote, awake, syncAwake, checkArgs, runCapture,
  orderly: order.orderly, isAutoOrder: order.isAuto, setAutoOrder: order.setAuto,
  saveAppSettings: settings.save, startProxy: (keeper ?? proxy).start, stopProxy: (keeper ?? proxy).stop,
});
watchQuota({ telegram, views, settingsView });
sampleActivity(activity);

onShutdown(() => {
  keeper?.end();
  remote.close();
  awake.set(false);
  closeTelegram();
  jobs.close();
  return proxy.close();
});

const server = createHttpServer([
  ...proxyRoutes({ actions, output: proxy.output }),
  ...commandRoutes({ jobs }),
  ...accountRoutes({ actions }),
  ...remoteRoutes({ remote }),
  ...telegramRoutes({ telegram, chats, deliver, hook }),
  ...connectRoutes({ rules, ide, hook, claudeApp, windows }),
]);

async function readFiles() {
  await ensureConfig();
  if (HOSTED) await closeProxy(remote.editConfig);
  await settings.load();
}
async function checkPort() {
  if (HOSTED) return;
  if (await portOpen(UI_PORT)) throw new CannotStart(`UI_PORT ${UI_PORT} is busy; run with UI_PORT=<another port>.`);
}
async function listen() {
  if (HOSTED) {
    await listenOn(server, PAGE_SOCKET, 0o660);       // whoever opens the page can do everything
    console.log(`Agent Pool: page on ${PAGE_SOCKET}, devices on ${SHARE_SOCKET}, proxy on port ${PROXY_PORT}.`);
    return keeper.begin();
  }
  server.listen(UI_PORT, '127.0.0.1');
  await once(server, 'listening');        // throws when it cannot
  console.log(`Agent Pool UI:  http://127.0.0.1:${UI_PORT}/${DEMO ? '   (DEMO, simulated data)' : ''}`);
  console.log(`Config:         ${CONFIG_PATH}`);
  console.log(`Proxy port:     see the config (default ${PROXY_PORT}); never 3456.`);
  console.log('Ctrl+C to quit (a proxy started from the UI stops too).');
  tellApp({ type: 'ready', url: `http://127.0.0.1:${UI_PORT}/` });
}
const syncHook = () => hook.sync().catch(e => console.error(`Telegram prompts: ${e.message}`));
// listen() before syncHook: putting the program for editors in place ends with a trial run of it, which on
// Windows may take seconds, and the desktop app shows no window until this says it is ready.
await startUp([readFiles, checkPort, remote.init, telegram.init, listen, syncHook, deliver.tellUnsent]);
