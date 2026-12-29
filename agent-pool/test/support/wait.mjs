// Waiting for something to become true.
export const sleep = ms => new Promise(r => setTimeout(r, ms));

/** The first truthy value of `check`; throws with `what` and `context()` when it takes longer than `ms`. */
export async function until(what, check, ms = 15_000, context = () => '') {
  for (const start = Date.now(); Date.now() - start < ms;) {
    const value = await check();
    if (value) return value;
    await sleep(100);
  }
  throw new Error(`timeout: ${what}\n${context()}`);
}
