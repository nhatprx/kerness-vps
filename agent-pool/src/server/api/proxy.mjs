// API: the overview, and the proxy itself: start, stop, its output, and keeping the computer awake while it runs.

import { readBody, send } from '../http-io.mjs';
import { stream } from '../live-output.mjs';

/**
 * @param actions from createPoolActions()
 * @param output what the proxy printed, for live-output.mjs
 */
export function proxyRoutes({ actions, output }) {
  const outcome = (res, err) => send(res, err ? 409 : 200, err ? { error: err } : { ok: true });
  return [
    ['GET', '/api/overview', async ({ res }) => send(res, 200, await actions.overview())],
    ['POST', '/api/proxy/start', async ({ res }) => outcome(res, await actions.startProxy())],
    ['POST', '/api/proxy/stop', async ({ res }) => outcome(res, await actions.stopProxy())],
    ['GET', '/api/proxy/stream', ({ res }) => stream(res, output)],
    ['POST', '/api/awake', async ({ req, res }) => {
      const { on } = await readBody(req);
      try {
        await actions.setAwake(!!on);
      } catch (e) { return send(res, e.unsupported ? 409 : 500, { error: e.message }); }
      send(res, 200, { ok: true });
    }],
  ];
}
