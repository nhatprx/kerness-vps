// What the user writes in a chat, read from the lines of its transcript, and each message reported once.
//
// A message typed while the agent is at work is written down twice: at once, as queued, and when the agent takes
// it. By then several can have become one line: joined with line breaks when all were plain text, else as blocks of
// one message. One typed while the agent is idle is queued too, for a moment: the next line takes it out again.

const TAGS = /<(ide_[a-z_]+|system-reminder|command-[a-z]+|local-command-[a-z]+|task-notification)>[\s\S]*?<\/\1>/g;
// Queued like the user's own words, but from another agent: the report of a subagent, a message of another session.
const FROM_AGENT = /^\s*(Another Claude session sent [^\n]*\n\s*)?<(agent-message|cross-session-message)[\s>]/;
const MAX_EARLY = 20;

/** The words themselves, without what the CLIs put around them. */
export const strip = text => text.replace(TAGS, '').replace(/<\/?pasted_content[^>]*>/g, '').trim();

const blocks = content => {
  if (typeof content === 'string') return [content];
  if (!Array.isArray(content)) return [];
  return content.map(b => b?.type === 'text' ? b.text : b?.type === 'image' ? '[image]' : '');
};

function claudeLine(o, at) {
  if (o.type === 'queue-operation') {
    if (o.operation !== 'enqueue' || typeof o.content !== 'string' || FROM_AGENT.test(o.content)) return null;
    const text = strip(o.content);
    return text ? { text, parts: [text], at, queued: true } : null;
  }
  const w = o.type === 'attachment' && o.attachment;      // taken in the middle of a turn
  if (w && w.type === 'queued_command' && w.commandMode === 'prompt' && !w.isMeta) {
    o = { ...o, type: 'user', origin: w.origin, message: { content: w.prompt } };
  }
  if (o.type !== 'user' || o.isSidechain || o.isMeta || o.isCompactSummary) return null;
  if (o.origin?.kind && o.origin.kind !== 'human') return null;
  return blocks(o.message?.content);
}

const CODEX_OWN = /^\s*(<(environment_context|user_instructions|permissions|turn_aborted)|# AGENTS\.md)/;
function codexLine(o) {
  const p = o.payload || {};
  if (p.type !== 'message' || p.role !== 'user' || !Array.isArray(p.content)) return null;
  return p.content.map(c => c?.type === 'input_image' ? '[image]' : c?.text || '').filter(t => !CODEX_OWN.test(t));
}

/**
 * What the user wrote, or null for any other line: { text, parts, at, oneOff, cwd }, `parts` being its blocks.
 * With `queued` it was typed while another turn may be running; { stopped, at } when the user stopped the turn.
 */
export function readUser(kind, line) {
  if (!(kind === 'claude' ? /"type":"(user|queued_command|queue-operation)"/ : /"role":"user"/).test(line)) return null;
  let o;
  try { o = JSON.parse(line); } catch { return null; }
  const at = Date.parse(o.timestamp) || 0, found = kind === 'claude' ? claudeLine(o, at) : codexLine(o);
  if (!found || found.queued) return found;
  const text = strip(found.join('\n'));
  if (/^\[Request interrupted by user[^\]]*\]$/.test(text)) return { stopped: true, at };
  return text ? { text, parts: found.map(strip).filter(Boolean), at, oneOff: o.entrypoint === 'sdk-cli', cwd: o.cwd } : null;
}

/** A part without the messages at its start that were reported already; those are taken out of `early`. */
function unreported(part, early) {
  let left = part;
  while (left) {
    const i = early.findIndex(t => left.startsWith(t) && /^[ \t]*(\n|$)/.test(left.slice(t.length)));
    if (i < 0) break;
    left = left.slice(early[i].length).trim();
    early.splice(i, 1);
  }
  return left;
}

/** Follows one chat. @param report ({ text, parts, at } or { stopped, at }) */
export function createTyped(report) {
  const early = [];            // reported when typed, not taken by the agent yet
  let unsure = null;           // just queued: the next line says whether the agent was at work
  let idle = null;             // the text of one that was not: its own line follows

  function atWork(u) {
    early.push(u.text);
    if (early.length > MAX_EARLY) early.shift();
    report(u);
  }
  return {
    get unsure() { return !!unsure; },
    /** Nothing follows the last line, so the message in it waits for the agent. */
    settle() {
      if (unsure) atWork(unsure);
      unsure = null;
    },
    /** @param u what readUser made of the line */
    line(line, u, oneOff) {
      if (unsure && line.includes('"type":"queue-operation"') && line.includes('"operation":"dequeue"')) {
        idle = unsure.text;
        unsure = null;
        return;
      }
      this.settle();
      if (!u) return;
      if (u.queued) {
        if (!oneOff) unsure = u;
        return;
      }
      if (u.stopped) return void report(u);
      const parts = u.text === idle ? u.parts : u.parts.map(p => unreported(p, early)).filter(Boolean);
      idle = null;
      if (parts.length && !u.oneOff) report({ ...u, parts, text: parts.join('\n') });
    },
  };
}
