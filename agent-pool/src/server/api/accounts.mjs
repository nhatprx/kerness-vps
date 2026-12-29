// API: the order of the accounts, and when to stop serving.

import { readBody, send } from '../http-io.mjs';

/** Runs a change, and answers 409 with the reason when it fails. */
async function change(res, run) {
  try { await run(); } catch (e) { return send(res, 409, { error: e.message }); }
  send(res, 200, { ok: true });
}

export function accountRoutes({ actions }) {
  return [
    // Account order from the list (drag and drop): top is used first.
    ['POST', '/api/accounts/order', async ({ req, res }) => {
      const { accounts } = await readBody(req);
      await change(res, () => actions.setOrder(accounts));
    }],
    ['POST', '/api/accounts/auto-order', async ({ req, res }) => {
      const { on } = await readBody(req);
      await change(res, () => actions.setAutoOrder(!!on));
    }],
    // Stop serving when the chosen accounts are out of quota (engine/src/stop-guard.js).
    ['POST', '/api/stop-rule', async ({ req, res }) => {
      const { mode, accounts } = await readBody(req);
      await change(res, () => actions.setStopRule({ mode, accounts }));
    }],
  ];
}
