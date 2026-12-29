// Messages on their way into a chat that is open in an editor. The program there may hold one back for a while, and
// until Claude Code has it, it can be taken back. Only that program knows whether it still could.

const TAKEN_BACK_MS = 2000;      // a program that does not answer must not hold up /stop

/** @param withdraw (id): asks the program in the editor for what it still holds of this chat */
export function createEntering({ withdraw }) {
  const all = new Map();         // chat id -> { n: how many messages, counted: whether takeBack() tells of them, over }
  return {
    /** `n` messages go into a chat, as one. `end(lost)` must be called; it returns whether the user is told already. */
    begin(id, n) {
      const going = { n, counted: false };
      going.over = new Promise(done => {
        going.end = lost => {
          if (all.get(id) === going) all.delete(id);
          done(lost);
          return going.counted;
        };
      });
      all.set(id, going);
      return going;
    },
    /** @returns {Promise<number>} how many messages for this chat were taken back */
    async takeBack(id) {
      const going = all.get(id);
      if (!going || going.counted) return 0;
      going.counted = true;
      withdraw(id);
      let timer;
      const late = new Promise(done => { timer = setTimeout(done, TAKEN_BACK_MS, null); });
      const lost = await Promise.race([going.over, late]);
      clearTimeout(timer);
      if (lost === null) going.counted = false;      // what becomes of it is told when it is known
      return lost || 0;
    },
    each: tell => all.forEach((going, id) => tell(id, going.n)),
  };
}
