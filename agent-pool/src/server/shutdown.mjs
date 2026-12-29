// Starts the server step by step, and ends it when a step fails or when it is asked to: by a signal, or by the desktop
// app that started it.
// Once the end has begun nothing is started any more: whatever starts a process asks isEnding() first.

const LAST_MS = 300;        // for what was just asked to stop
const MAX_MS = 2500;        // for a step of the start that does not end
const CLOSE_MS = 14_000;    // for what close() waits for: the proxy on Windows. The desktop app waits a little longer (STOP_MS in main.cjs)

export const CLOSING = 'Agent Pool is closing.';

/** Why the app cannot start, in words for its user. */
export class CannotStart extends Error {}

let ending = false;
export const isEnding = () => ending;

let start = Promise.resolve();
let stopAll = () => {};
const pause = ms => new Promise(r => { setTimeout(r, ms); });
const within = (ms, work) => Promise.race([work, pause(ms)]);

async function end(code) {
  if (ending) return;       // asked twice: a signal, and the app that goes away
  ending = true;
  try {
    // The step of the start that is under way may be writing a file.
    await Promise.all([within(CLOSE_MS, stopAll()), within(MAX_MS, start), pause(LAST_MS)]);
  } catch (e) {
    console.error(`Closing: ${e.message}`);
  }
  process.exit(code);
}

/** Runs the steps of the start one after another. None begins once the end has. One that throws ends the app. */
export function startUp(steps) {
  const run = async () => {
    try {
      for (const step of steps) {
        if (ending) return;
        await step();
      }
    } catch (e) {
      // The system's own errors say enough too. Any other is a mistake in the code, to be located.
      console.error(e instanceof CannotStart || e?.code ? e.message : e);
      end(1);               // not awaited: it waits for this start
    }
  };
  start = run();
  return start;
}

/** @param close stops everything that runs, and gives a promise when some of it has to be waited for */
export function onShutdown(close) {
  stopAll = close;
  const shutdown = () => end(0);
  process.on('SIGINT', shutdown);
  process.on('SIGTERM', shutdown);
  // Started by the desktop app: it asks over IPC (signals do not reach a child on Windows), and if the app
  // goes away without asking, the server goes with it. Nobody reads what is printed then.
  if (!process.send) return;
  for (const out of [process.stdout, process.stderr]) out.on('error', () => {});
  process.on('message', m => { if (m?.type === 'shutdown') shutdown(); });
  process.on('disconnect', shutdown);
  if (!process.connected) shutdown();      // it went away before this
}

/** Tells the desktop app, unless it went away: without the callback Node ends this process for that. */
export function tellApp(message) {
  if (process.connected) process.send(message, () => {});
}
