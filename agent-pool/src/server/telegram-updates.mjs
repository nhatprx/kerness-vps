// The order in which what the user does in Telegram is handled.
//
// Messages, and the buttons that choose a chat, go one after the other: where a message goes depends on those before
// it. Any other button is handled at once, whatever is being waited for.

const CHOOSES = /^[osew]:/;      // opens a chat, says which one a message is for, shows earlier turns, writes to it

/** @param failed (error): something in one of them went wrong; the next go on */
export function createUpdates({ failed }) {
  let last = Promise.resolve();
  const guarded = async run => {
    try { await run(); } catch (e) { failed(e); }
  };
  const inTurn = run => { last = last.then(() => guarded(run)); };
  return {
    inTurn,
    take(update, run) {
      const pressed = update.callback_query;
      if (pressed && !CHOOSES.test(pressed.data)) guarded(run);
      else inTurn(run);
    },
  };
}
