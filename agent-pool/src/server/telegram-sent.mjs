// What was sent to agents from Telegram and is not answered yet, and which agents are at work.
//
// A chat written to from Telegram is marked: its answer, and what the agent asks on the way, go to Telegram even when
// the chat is muted or that is turned off. The words are kept until they turn up in the transcript, so that they are
// not taken for something typed on the computer.

import { strip } from './user-lines.mjs';

const UNSEEN_MS = 5 * 60_000;            // words that do not turn up in a chat at rest are given up after this,
const UNSEEN_AT_WORK_MS = 2 * 3600_000;  // and after this where one long step may hold them up
const MAX_CHATS = 200;
const TURN_BEGINS_MS = 500;              // a turn that begins at once can seem to begin before the last one was over
const PICTURE = '[image]';

/** A path at the start is none. */
const isCommand = text => /^\/[\w:-]+(\s|$)/.test(text);
const args = command => command.replace(/^\S+\s*/, '');
/** Claude Code may write a command down under another name: /review as /code-review. */
const same = (own, part) => own === part || (isCommand(own) && isCommand(part || '') && args(own) === args(part));

/** Takes one message out of the parts of a line: its pictures, then its text. False when it is not in there. */
function cutOut(parts, { text, images }) {
  const own = [...Array(images).fill(PICTURE), ...(text ? [text] : [])];
  const at = parts.findIndex((_, i) => own.every((x, k) => same(x, parts[i + k])));
  if (at < 0) return false;
  parts.splice(at, own.length);
  return true;
}

export function createSent() {
  // chat id -> { sends: [{ at, run, words, seen, queued, from }], taken }. run: it runs in the background. words:
  // { text, images }, until they were seen in the transcript. seen: when; taken: when the last were. queued: a command
  // that waits for the turns before its own; from: when the last of those was over.
  const marks = new Map();
  const atWork = new Map();      // chat id -> when it last did something, by the clock of its transcript
  const endedAt = new Map();     // chat id -> when a turn or a run was last over: what came before is not worked on

  /** Keeps the sends that pass; without any the chat is not marked. */
  function keep(id, test) {
    const m = marks.get(id);
    if (!m) return null;
    m.sends = m.sends.filter(test);
    if (m.sends.length) return m;
    marks.delete(id);
    return null;
  }
  function markOf(id) {
    const limit = Date.now() - (atWork.has(id) ? UNSEEN_AT_WORK_MS : UNSEEN_MS);
    return keep(id, s => !s.words || s.at > limit);
  }
  function note(map, id, at) {
    const last = Math.max(at, map.get(id) || 0);
    map.delete(id);
    map.set(id, last);
    if (map.size > MAX_CHATS) map.delete(map.keys().next().value);
  }
  const isOver = (id, at) => at <= endedAt.get(id);
  /** It did something then. Lines are read late: one from before the end does not count. */
  const works = (id, at) => { if (!isOver(id, at)) note(atWork, id, at); };
  /** Nothing up to `at` is worked on any more, but for what went into an editor meanwhile. */
  function runOver(id, at) {
    note(endedAt, id, at);
    if (isOver(id, atWork.get(id)) && !marks.get(id)?.sends.some(s => !s.run)) atWork.delete(id);
  }
  // Many commands never turn up as they were typed: nothing is concluded from their absence.
  const unread = s => !!s.words && !isCommand(s.words.text);
  const toCome = (s, at) => unread(s) || s.queued || s.from >= at;
  /** An answer, a stop, or another end of a turn. One from before the message, or before the agent took it, is not its end. */
  function turnEnded(id, at) {
    const m = markOf(id);
    if (m && !m.sends.some(s => toCome(s, at)) && Math.max(m.sends.at(-1).at, m.taken) <= at) marks.delete(id);
    if (markOf(id)) note(endedAt, id, at);      // what was sent is still to be worked on
    else runOver(id, at);
  }

  /** The first command that waits is next, unless words from before it are: each has a turn of its own. */
  function nextCommand(id, at) {
    const sends = markOf(id)?.sends || [], i = sends.findIndex(s => s.queued && s.at < at);
    if (i < 0 || sends.slice(0, i).some(s => unread(s) || s.seen > at - TURN_BEGINS_MS)) return;
    sends[i].queued = false;
    sends[i].from = at;
  }

  return {
    atWork, works, isOver, turnEnded, runOver,
    /** A turn in an editor was over, as its program says. `again`: the next one has begun since, and its end is to come. */
    turnOver(id, at, again) {
      nextCommand(id, at);
      if (!again) turnEnded(id, at);
    },
    /** What just went into the editor waits there: the agent is at work. Its words tell when it is taken, a command's do not. */
    queued(id) {
      const s = marks.get(id)?.sends.findLast(x => !x.run);
      if (s?.words && isCommand(s.words.text)) s.queued = true;
    },
    /**
     * A message goes to this chat now. Returns what takes that back when it did not get there. `msg` is null for a run
     * in the background: its line in the transcript says so itself.
     */
    sending(id, msg) {
      const m = markOf(id) || { sends: [], taken: 0 }, at = Date.now(), before = atWork.get(id);
      const send = { at, run: !msg, words: msg && { text: strip(msg.text || ''), images: msg.images?.length || 0 } };
      marks.set(id, m);
      m.sends.push(send);
      note(atWork, id, at);
      return function undo() {
        keep(id, s => s !== send);
        if (atWork.get(id) !== at) return;          // it did something meanwhile
        if (before && !isOver(id, before)) atWork.set(id, before);
        else atWork.delete(id);
      };
    },
    /** The parts of a line of the user that were not sent from here. */
    foreign(id, parts, at) {
      const m = markOf(id), left = [...parts];
      for (const s of m?.sends || []) {
        if (!s.words || !cutOut(left, s.words)) continue;
        Object.assign(s, { words: null, seen: at, queued: false });
        m.taken = at;
      }
      return left;
    },
    /** Since when the user waits for this chat, or null. */
    since: id => markOf(id)?.sends[0].at ?? null,
    /** The run in the background is over. What went into an editor meanwhile is not. */
    runEnded(id, at) {
      keep(id, s => !s.run || s.at > at);
      runOver(id, at);
    },
    /** The chat is not open in an editor any more. Returns how many messages sent there the agent had not read. */
    editorClosed(id, at) {
      const over = s => !s.run && s.at <= at;
      const lost = markOf(id)?.sends.filter(s => over(s) && unread(s)).length || 0;
      keep(id, s => !over(s));
      if (!markOf(id)) runOver(id, at);             // otherwise a run goes on
      return lost;
    },
    clear() {
      marks.clear();
      atWork.clear();
      endedAt.clear();
    },
  };
}
