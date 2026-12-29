// Messages into chats that are open in an editor: the program Claude Code is started through there (editor-program.mjs), and
// the setting of each connected editor that names it. A chat that does not start is worse than a message that does not
// arrive, so the setting only stays where that program was just seen to run.

import { join } from 'node:path';
import { canHaveProgram, installedProgram, installProgram, makeProgram, PROGRAM } from './editor-program.mjs';
import { DATA_DIR, DEMO } from './environment.mjs';

const WRAPPER = join(DATA_DIR, PROGRAM);
const WIN = process.platform === 'win32';
const AGAIN = 'Agent Pool tries again every minute.';

/** @param inTurn runs a change after the one before it, for what is tried again here */
export function createTelegramEditors({ telegram, ide, deliver, helper, inTurn, retryMs }) {
  let wrapTaken = [];            // editors with a process wrapper of the user's own
  // What the program for editors does here: 'reaches', 'starts' or null, see installedProgram(). On Windows only a trial
  // run tells, so until then the page and the bot say that an open chat has to be closed first.
  let does = WIN ? null : 'reaches';
  let problem = null;            // why the newest program is not in place, in words for the user
  let notSet = null;             // which editors could not be set up, and why
  let retry = null;

  /** Puts the program in place. When that fails, what is there from before may still do. */
  async function putInPlace() {
    let why = null;
    try {
      await installProgram({ dir: DATA_DIR, sock: deliver.sock });
      does = 'reaches';
    } catch (e) {
      if (!WIN) throw e;             // what is there from before was not touched
      does = null;                   // until it was tried
      // Antivirus takes the launcher away now and then. Saying so beats a chat that silently cannot be written to.
      does = await installedProgram(DATA_DIR);
      const what = does === 'reaches' ? 'The program for editors stays the one from before'
        : 'Messages cannot go into a chat that is open in an editor';
      why = `${what}: ${e.message} ${AGAIN}`;
      if (why !== problem) console.error(`Telegram: ${e.message}`);       // once, not every minute
    }
    problem = why;
  }

  async function wrap() {
    if (DEMO) return;
    const on = telegram.options.control;
    if (on) await putInPlace();
    else problem = null;           // nothing is in anybody's way while the option is off
    await setEditors();
    if (!on) await makeProgram().catch(() => {});       // ahead of its use; tried again then, and said if it fails
  }

  /** Points the editors at the program. */
  async function setEditors() {
    clearTimeout(retry);
    const on = telegram.options.control, failures = [];
    // One that only starts Claude Code is in nobody's way where it is set, and is set nowhere else.
    if (!on || does !== 'starts') {
      wrapTaken = await ide.wrap(on && does ? WRAPPER : null, WRAPPER, why => failures.push(why));
    }
    notSet = on && failures.length ? `${failures.join(' ')} ${AGAIN}` : null;
    if (problem || notSet) tryAgain();
    helper.settle(on && does === 'reaches');          // not waited for: it runs the editor's own program, which takes seconds
  }
  /** From the start, also when only an editor could not be set up: the program may have gone since it was seen to run. */
  function tryAgain() {
    clearTimeout(retry);
    retry = setTimeout(() => inTurn(wrap).catch(tryAgain), retryMs).unref();
  }

  return {
    wrap,
    /** Whether a message gets into a chat that is open in a connected editor, as far as the editors go. */
    reaches: () => does === 'reaches' && !notSet,
    /** Why it does not, or which older program is still in use. Null while nothing is wrong. */
    problem: () => [problem, notSet].filter(Boolean).join(' ') || null,
    /**
     * Whether turning the option on will write claudeCode.claudeProcessWrapper into the editors' settings. That is
     * what has to be disclosed before the user agrees, so it asks whether the program is here or can be made, not
     * whether a trial run has proved it: both only happen afterwards.
     */
    sets: () => !DEMO && canHaveProgram(),
    wrapTaken: () => wrapTaken,
    close: () => clearTimeout(retry),
  };
}
