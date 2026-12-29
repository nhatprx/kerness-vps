// Runs between an editor's Claude Code extension and Claude Code (the extension's own setting
// claudeCode.claudeProcessWrapper), so that a message from Telegram goes into the chat that is open there,
// the same way as one typed in the editor: a line of stream-json on Claude Code's input.
//
// Everything else passes through as it is. Without Agent Pool this only passes through, so the editor keeps
// working when the app is closed. Copied to the data folder with route-link.mjs: node built-ins only, nothing else from the app.
//
//   route-wrapper.mjs <socket, or the file about the pipe> <claude> <arguments…>
import { spawn } from 'node:child_process';
import { randomUUID } from 'node:crypto';

const [sock, bin, ...args] = process.argv.slice(2);
function flag(n) {
  const i = args.findIndex(a => a === n || a.startsWith(n + '='));
  if (i < 0) return null;
  return args[i].includes('=') ? args[i].slice(n.length + 1) : args[i + 1];
}
const NL = 10, WORDS_MS = 300;
// With --fork-session the id is a new one, known when Claude Code says it.
let session = args.includes('--fork-session') ? null : flag('--resume') || flag('--session-id');
let child = null, link = null, busy = false, started = false, atLineStart = true, go = null;
const waiting = [];                        // what to do between the editor's lines; `send`: the key of a message
const ours = new Map();                    // request id -> what to do with its answer, which is not for the editor
let models = null, model = null, mode = flag('--permission-mode');

const tell = o => { if (link) link.write(JSON.stringify(o) + '\n'); };
/** Our lines go in between the editor's, never inside one, and not before its first. */
function flush() { while (child && started && (atLineStart || closed()) && waiting.length) waiting.shift()(); }
const closed = () => !child.stdin.writable, CLOSED = 'the chat was just closed in the editor. Send this again.';
/** @param then (error): once Claude Code's input has it, or never will */
const inject = (o, then) => closed() ? then?.(true) : child.stdin.write(JSON.stringify(o) + '\n', then);

/** A request of ours. `then` gets the answer. */
function request(what, then = () => {}) {
  const id = randomUUID();
  ours.set(id, then);
  inject({ type: 'control_request', request_id: id, request: what });
}

/** The app takes a message back. One that Claude Code has already stays there. */
function withdraw({ drop, why }) {
  const i = waiting.findIndex(w => w.send === drop);
  if (i < 0) return;
  waiting.splice(i, 1);
  tell({ ack: drop, error: why || 'withdrawn' });
}
function command(m) {
  if (m.go) return go?.();
  if (m.drop) return withdraw(m);
  if (m.send) waiting.push(Object.assign(() => {
    const was = busy, done = e => tell(e ? { ack: m.send, error: CLOSED } : { ack: m.send, busy: was });
    inject({ type: 'user', uuid: randomUUID(), session_id: '', parent_tool_use_id: null, message: { role: 'user', content: m.content } }, done);
  }, { send: m.send }));
  if (m.interrupt) waiting.push(() => request({ subtype: 'interrupt' }));
  if (m.setModel) waiting.push(() => request({ subtype: 'set_model', model: m.setModel }, r => {
    const done = r.subtype === 'success';
    if (done) model = r.response?.model || m.setModel;
    tell({ ack: m.n, model: done ? model : null, error: r.error });
  }));
  // Effort, ultracode, mode: set for this session only, then read back, since what it does not know is passed over in silence.
  if (m.state) waiting.push(() => {
    const todo = [], { mode: to, ...settings } = m.state;
    if (Object.keys(settings).length) todo.push({ subtype: 'apply_flag_settings', settings });
    if (to) todo.push({ subtype: 'set_permission_mode', mode: to });
    const read = r => {
      const { effort = null, ultracode, ultracodeAvailable } = r.response?.applied || {}, now = mode === 'manual' ? 'default' : mode;
      tell({ ack: m.n, state: { effort, ultracode: !!ultracode, ultracodeOk: !!ultracodeAvailable, mode: now } });
    };
    const next = () => (todo.length ? request(todo.shift(), set) : request({ subtype: 'get_settings' }, read));
    function set(r) {
      if (r.subtype !== 'success') return tell({ ack: m.n, error: r.error || 'refused' });
      if (r.response?.mode) mode = r.response.mode;
      next();
    }
    next();
  });
  flush();
}
/** What the app is told first. `turns`: this says when a turn begins and ends. A tab may run an older copy that does not. */
function greet(to) {
  link = to;
  tell({ hello: 1, turns: 1, session, pid: process.pid, starting: !child, models, model });
}
let words = '', fresh = false, telling = null;
/** The answer as it is being written, for the app: a few times a second, and not what helpers of the agent write. */
function written(line) {
  if (!link || !/"text_delta"|"content_block_start"/.test(line.subarray(0, 300).toString('latin1'))) return;
  let m;
  try { m = JSON.parse(line); } catch { return; }
  if (m.parent_tool_use_id) return;
  if (m.event?.content_block?.type === 'text') [words, fresh] = ['', true];
  else if (m.event?.delta?.type === 'text_delta') words += m.event.delta.text;
  else return;
  telling ??= setTimeout(() => {
    tell({ words, fresh });
    [words, fresh, telling] = ['', false, null];
  }, WORDS_MS);
}

const listed = x => ({
  value: x.value, id: x.resolvedModel, name: x.displayName, about: x.description,
  efforts: x.supportsEffort === false ? [] : x.supportedEffortLevels,
});
/** What Claude Code says, line by line: which chat this is, whether it is at work. False: ours, not the editor's. */
function heard(line) {
  // Most lines are pieces of an answer being written: known by their beginning. The others are read whole.
  if (line.subarray(0, 40).includes('"type":"stream_event"')) {
    busy = true;
    written(line);
    return true;
  }
  let m;
  try { m = JSON.parse(line); } catch { return true; }
  if (m.type === 'result' || m.type === 'assistant' || (m.type === 'user' && m.isReplay)) {
    tell({ moved: 1, ended: m.type === 'result' });
  }
  if (m.type === 'result') busy = false;
  else if (m.type === 'assistant') busy = true;
  else if (m.type === 'system' && m.permissionMode && m.subtype !== 'init') mode = m.permissionMode;
  else if (m.type === 'system' && m.subtype === 'init') {
    [busy, mode] = [true, m.permissionMode || mode];
    tell({ begun: 1 });
    if (m.session_id && m.session_id !== session) tell({ session: session = m.session_id });
    if (m.model && m.model !== model) tell({ model: model = m.model });
  } else if (m.type === 'control_response') {
    const r = m.response || {}, mine = ours.get(r.request_id);
    if (mine) {
      ours.delete(r.request_id);
      mine(r);
      return false;
    }
    // The editor's first question: Claude Code answers with the models there are.
    if (r.response?.current_permission_mode) mode = r.response.current_permission_mode;
    if (Array.isArray(r.response?.models)) tell({ models: models = r.response.models.map(listed) });
  }
  return true;
}

const full = new Set();
/** Stops reading `from` until `to` has room again: asked once, however many lines come before that. */
function hold(from, to) {
  if (full.has(to)) return;
  full.add(to);
  from.pause();
  to.once('drain', () => {
    full.delete(to);
    from.resume();
  });
}
function start() {
  const { ELECTRON_RUN_AS_NODE: _, ...env } = process.env;
  child = spawn(bin, args, { stdio: ['pipe', 'pipe', 'inherit'], env, windowsHide: true });
  child.on('error', e => {
    console.error(e.message);
    process.exit(127);
  });
  child.stdin.on('error', () => {});
  process.stdin.on('data', d => {
    if (!d.length) return;
    [started, atLineStart] = [true, d[d.length - 1] === NL];
    if (!child.stdin.write(d)) hold(process.stdin, child.stdin);
    flush();
  });
  const end = () => {
    child.stdin.end();
    flush();                  // what still waits is answered: it is not taken any more
  };
  process.stdin.on('end', end);
  process.stdin.on('error', end);
  let rest = [];
  const out = b => { if (!process.stdout.write(b)) hold(child.stdout, process.stdout); };
  child.stdout.on('data', d => {
    for (let i; (i = d.indexOf(NL)) >= 0; d = d.subarray(i + 1)) {
      const line = Buffer.concat([...rest, d.subarray(0, i + 1)]); rest = [];
      if (heard(line)) out(line);
    }
    if (d.length) rest.push(d);
  });
  child.stdout.on('end', () => { if (rest.length) out(Buffer.concat(rest)); });
  process.stdout.on('error', () => child.kill());
  // Everything said is handed over before this ends.
  child.on('close', (code, signal) => process.stdout.write('', () => {
    if (!signal) return process.exit(code ?? 1);
    process.removeAllListeners(signal);
    process.kill(process.pid, signal);
    setTimeout(() => process.exit(1), 200);
  }));
}
for (const s of ['SIGTERM', 'SIGINT', 'SIGHUP']) process.on(s, () => { if (child) child.kill(s); else process.exit(1); });

// A message from Telegram may be running in this very chat, in the background: the app says when it is over.
const { dial } = await import('./route-link.mjs').catch(() => ({}));      // without it Claude Code starts all the same
if (dial) await new Promise(r => {
  go = r;
  dial({ sock, greet, hear: command, gone: () => { link = null; }, never: r });
  setTimeout(r, session ? 60_000 : 500);
});
go = null;
start();
