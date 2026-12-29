// Messages from Telegram that no agent has yet: kept until a run in the background ends, or on their way to a chat.
// Until one is handed over it can be dropped, also while the app still looks where the chat is open.

import { joined } from './telegram-text.mjs';

export function createWaiting() {
  const kept = new Map();      // chat id -> messages for its next turn
  const coming = new Map();    // chat id -> those on their way: { n: how many messages, dropped }

  function dropKept(id) {
    const n = kept.get(id)?.length || 0;
    kept.delete(id);
    return n;
  }
  function drop(id) {
    let n = dropKept(id);
    for (const way of coming.get(id) || []) {
      n += way.n;
      way.dropped ||= way.n > 0;
      way.n = 0;
    }
    return n;
  }
  return {
    has: id => kept.has(id),
    keep(id, msg) { kept.set(id, [...(kept.get(id) || []), msg]); },
    /** `n` messages set out for a chat. `arrived` must be called when they are handed over, kept, or refused. */
    setOut(id, n) {
      const way = { n, dropped: false }, all = coming.get(id) || new Set();
      coming.set(id, all.add(way));
      way.arrived = () => {
        way.n = 0;
        all.delete(way);
        if (!all.size && coming.get(id) === all) coming.delete(id);
      };
      return way;
    },
    /** Those that were kept set out now. */
    take(id, way) {
      const list = kept.get(id) || [];
      kept.delete(id);
      way.n = list.length;
      return list;
    },
    /** `msg`, which is on its way, with those kept before it. They set out with it. */
    before(id, msg, way) {
      const list = kept.get(id) || [];
      kept.delete(id);
      way.n += list.length;
      return joined([...list, msg]);
    },
    /** Both return how many messages will not be sent: those kept for the next turn, or also those on their way. */
    dropKept, drop,
    chats: () => [...new Set([...kept.keys(), ...coming.keys()])],
  };
}
