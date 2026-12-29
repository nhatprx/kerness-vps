// API: what the agents on this computer get from the pool: the global rules, and the connection of the IDEs and the Claude app.

import { DEMO } from '../environment.mjs';
import { readBody, send } from '../http-io.mjs';

const MAX_RULES = 1024 * 1024;   // rules.mjs has the real limit
const NOT_IN_DEMO = 'Demo mode: connecting an IDE is disabled (it would point the IDE at a proxy that does not run).';

const APP_NOT_IN_DEMO = 'Demo mode: connecting the Claude app is disabled (its proxy does not run).';

export function connectRoutes({ rules, ide, hook, claudeApp, windows }) {
  return [
    // Global rules: the proxy adds them to every request (engine/src/pool-rules.js).
    ['GET', '/api/rules', async ({ res }) => send(res, 200, await rules.get())],
    ['POST', '/api/rules', async ({ req, res }) => {
      const body = await readBody(req, MAX_RULES);
      try { send(res, 200, await rules.save(body)); } catch (e) { send(res, 400, { error: e.message }); }
    }],
    // IDE: point the Claude Code extension of VS Code / Cursor / ... at this pool (writes the IDE's settings.json).
    ['GET', '/api/ide', async ({ res }) => send(res, 200, { demo: DEMO, ...(await ide.list()) })],
    // Only how far the open windows are, asked for again and again: the whole list looks through the computer.
    ['GET', '/api/ide/switching', async ({ res }) => send(res, 200, windows.states())],
    ['POST', /^\/api\/ide\/(connect|disconnect)$/, async ({ req, res, match }) => {
      if (DEMO) return send(res, 409, { error: NOT_IN_DEMO });
      const { id } = await readBody(req);
      if (typeof id !== 'string') return send(res, 400, { error: 'id required' });
      const done = await (match[1] === 'connect' ? ide.connect(id) : ide.disconnect(id));
      await hook.wrapEditors().catch(e => done.log.push(`Telegram: ${e.message}`));
      if (done.stale) windows.start(done.ide);        // not waited for: chats in them can be at work for long
      send(res, 200, { ok: done.ok, log: done.log, extension: done.extension });
    }],
    // The Claude desktop app: its settings for a gateway (claude-app.mjs).
    ['GET', '/api/claude-app', async ({ res }) => send(res, 200, { demo: DEMO, ...(await claudeApp.status()) })],
    ['POST', /^\/api\/claude-app\/(connect|disconnect)$/, async ({ res, match }) => {
      if (DEMO) return send(res, 409, { error: APP_NOT_IN_DEMO });
      send(res, 200, await claudeApp[match[1]]());
    }],
  ];
}
