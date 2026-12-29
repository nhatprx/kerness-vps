// The last overview from the server, which every view reads, and who redraws when a new one arrives.
// `state` is a live binding: importers always see the newest one. It is null until the first answer.

import { api } from './server-api.mjs';

export let state = null;

const views = [];
// Views are drawn in the order they are added; js/main.mjs adds them.
export const onOverview = draw => views.push(draw);

export async function loadOverview() {
  let next = null;
  try {
    next = await api('/api/overview');
  } catch {
    return; // the server is away for a moment: keep what is shown, the next round asks again
  }
  state = next;
  for (const draw of views) draw();
}
