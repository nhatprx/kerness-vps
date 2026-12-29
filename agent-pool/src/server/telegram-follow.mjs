// Which chats the user gets the answers of.

const MAX_FOLLOWED = 200;

/** @param sent from createSent(): what was sent from here is answered here, muted or off */
export function createFollow({ link, sent }) {
  /** Since when a chat is one the user chose, or null. */
  function chosenSince(id) {
    const { send, all, mute, follow } = link.cfg;
    if (!send) return null;
    if (all) return mute.includes(id) ? null : link.activeSince;
    return Object.hasOwn(follow, id) ? Math.max(follow[id], link.activeSince) : null;
  }

  async function setAll(all) {
    const { send: wasOn, all: wasAll, follow } = link.cfg;
    if (!all) return link.save({ all: false, send: wasOn && !!Object.keys(follow).length });
    if (!wasOn || !wasAll) link.activeSince = Date.now();
    return link.save({ send: true, all: true, mute: [] });
  }
  async function setSend(send) {
    const { send: wasOn, all, follow } = link.cfg;
    if (send && !wasOn) link.activeSince = Date.now();
    return link.save({ send, ...(send && !all && !Object.keys(follow).length ? { all: true, mute: [] } : {}) });
  }
  async function setOne(id, on) {
    const { send: wasOn, all, mute } = link.cfg;
    if (wasOn && all) {
      const others = mute.filter(x => x !== id);
      return link.save({ mute: on ? others : [...others, id].slice(-MAX_FOLLOWED) });
    }
    // Sending was off: this chat alone, not whatever was chosen before.
    const follow = wasOn ? { ...link.cfg.follow } : {};
    if (on) follow[id] = Date.now();
    else delete follow[id];
    const kept = Object.entries(follow).sort((a, b) => b[1] - a[1]).slice(0, MAX_FOLLOWED);
    return link.save({ send: kept.length > 0, all: false, follow: Object.fromEntries(kept) });
  }

  return {
    chosenSince,
    /** The answer to a message from here is sent, muted or off, and nothing else changes. */
    followedSince: id => chosenSince(id) ?? sent.since(id),
    /**
     * send: everything on or off. all: every chat, or only chosen ones. id, on: one chat. Turning sending on
     * with nothing chosen means all chats, and unchoosing the last one turns it off, so "on" always sends.
     */
    async set({ id, on, all, send }) {
      if (typeof send === 'boolean') return setSend(send);
      if (typeof all === 'boolean') return setAll(all);
      if (typeof id !== 'string' || !id) throw new Error('No chat given.');
      return setOne(id, on);
    },
  };
}
