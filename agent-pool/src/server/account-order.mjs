// The order the accounts are used in: set by hand, or kept by auto order (auto-order.mjs) every minute.

import { autoOrder } from './auto-order.mjs';
import { readConfig } from './pool-config.mjs';
import { liveStatus } from './proxy-status.mjs';

const EVERY_MS = 60_000;

/** @param edit what changes the engine's config: { editConfig, reloadProxy } of remote.mjs */
export function createAccountOrder({ settings, views, settingsView, edit }) {
  // One order change at a time: the timer, the toggle and a drag must not interleave.
  let queue = Promise.resolve();
  const orderly = fn => {
    const run = queue.then(fn);
    queue = run.catch(() => {});
    return run;
  };

  async function applyAuto() {
    const { autoOrder: on, manual } = settings.current;
    if (!on) return;
    const cfg = await readConfig();
    if (!cfg?.accounts?.length) return;
    // Accounts added since: remember the priority they came with.
    const fresh = cfg.accounts.filter(a => a.id && !Object.hasOwn(manual, a.id));
    if (fresh.length) await settings.save({ manual: { ...manual, ...Object.fromEntries(fresh.map(a => [a.id, a.priority ?? null])) } });
    const list = await views.withLive(await liveStatus(cfg));
    const next = autoOrder(list, { threshold: settingsView(cfg).threshold / 100 });
    if (next.every((a, i) => a === list[i] && a.priority === i)) return;
    await edit.editConfig({ op: 'order', accounts: next.map(a => ({ index: a.index, name: a.name })) });
    return edit.reloadProxy();
  }

  /** False when the order is stored, but the running proxy did not confirm that it took it over. */
  async function setAuto(on) {
    if (on === settings.current.autoOrder) return edit.reloadProxy();     // it may have refused the last time
    if (on) {
      await settings.save({ autoOrder: true, manual: {} });
      return applyAuto();
    }
    await edit.editConfig({ op: 'priorities', byId: settings.current.manual });
    await settings.save({ autoOrder: false, manual: {} });
    return edit.reloadProxy();
  }

  setInterval(() => orderly(applyAuto).catch(e => console.error(`Auto order: ${e.message}`)), EVERY_MS).unref();
  // For pool-actions.mjs, which has the change by hand and puts every change in the queue.
  return { orderly, isAuto: () => settings.current.autoOrder, setAuto };
}
