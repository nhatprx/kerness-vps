#!/usr/bin/env node
// Stands in for Claude Code: writes its transcript the way the real program does (2.1.356), and a log of what it got.
// Words in a message say what it does: SLOW takes a second, LONG five, HANG goes on until it is stopped, SILENT ends without an answer.
import { appendFileSync, writeSync } from 'node:fs';

// Asked before a run in the background. That is no turn, so nothing of it is written down.
const asked = { '--version': '2.1.356 (Claude Code)', auth: '{"loggedIn":true}' }[process.argv[2]];
if (asked) {
  writeSync(1, asked);
  process.exit(0);
}

const add = (file, o) => appendFileSync(file, `${JSON.stringify(o)}\n`);
const log = o => add(process.env.FAKE_LOG, { at: Date.now(), pid: process.pid, ...o });
const inEditor = process.argv.includes('--input-format') && !process.argv.includes('-p');
const entrypoint = inEditor ? 'claude-vscode' : 'sdk-cli';
const line = o => add(process.env.FAKE_TRANSCRIPT, { timestamp: new Date().toISOString(), cwd: process.cwd(), ...o });
const say = o => process.stdout.write(`${JSON.stringify(o)}\n`);
const textOf = content => typeof content === 'string' ? content : content.map(b => b.text || '').join('\n');
const answer = text => line({ type: 'assistant', entrypoint, message: { stop_reason: 'end_turn', content: [{ type: 'text', text }] } });
const user = content => line({ type: 'user', entrypoint, message: { role: 'user', content } });
const queue = (operation, content) => line({ type: 'queue-operation', operation, ...(typeof content === 'string' ? { content } : {}) });
const takes = text => /LONG/.test(text) ? 5000 : /SLOW/.test(text) ? 1000 : 50;

const queued = [];
let turn = null;
function finish() {
  if (!/SILENT/.test(turn.text)) answer(`ANSWER to ${turn.text}`);
  end();
}
function end() {
  clearTimeout(turn.timer);
  turn = null;
  say({ type: 'result', is_error: false });
  if (queued.length) begin(queued.splice(0));
}
/** Several that waited become one line: joined when all were plain text, else as blocks of one message. */
function begin(contents) {
  for (const _ of contents) queue('dequeue');
  const plain = contents.every(c => typeof c === 'string');
  const content = plain ? contents.join('\n') : contents.flatMap((c, i) => {
    const blocks = typeof c === 'string' ? [{ type: 'text', text: c }] : c;
    return i === contents.length - 1 ? blocks : blocks.map(b => b.type === 'text' ? { ...b, text: `${b.text}\n` } : b);
  });
  const text = textOf(content);
  // A command is written down under its name, without the words that were typed.
  user(/^\/[\w:-]+(\s|$)/.test(text) ? '<command-message>review</command-message>\n<command-name>/review</command-name>' : content);
  log({ got: text });
  say({ type: 'system', subtype: 'init', session_id: process.argv.at(-1) });
  say({ type: 'user', isReplay: true });
  turn = { text, timer: /HANG/.test(text) ? null : setTimeout(finish, takes(text)) };
}
function control({ request_id: id, request }) {
  say({ type: 'control_response', response: { subtype: 'success', request_id: id, response: {} } });
  if (request.subtype !== 'interrupt' || !turn) return;
  user([{ type: 'text', text: '[Request interrupted by user]' }]);
  end();
}
function chat(m) {
  if (m.type === 'control_request') return control(m);
  if (m.type !== 'user') return;
  queue('enqueue', m.message.content);
  if (turn) queued.push(m.message.content);
  else begin([m.message.content]);
}

// The app sends a program in an editor on only once it knows the tab, so this says that it does.
if (inEditor) add(`${process.env.FAKE_LOG}.tabs`, { pid: process.pid });

let input = '';
process.stdin.setEncoding('utf8').on('data', d => {
  input += d;
  if (!inEditor) return;
  const lines = input.split('\n');
  input = lines.pop();
  for (const l of lines) chat(JSON.parse(l));
}).on('end', () => {
  if (inEditor) return setTimeout(() => process.exit(0), 300);
  const text = input.startsWith('{') ? textOf(JSON.parse(input).message.content) : input;
  log({ start: text });
  queue('enqueue', text);
  queue('dequeue');
  user(text);
  process.on('SIGINT', () => {
    log({ end: text });
    process.exit(130);
  });
  if (/HANG/.test(text)) return setInterval(() => {}, 1000);
  setTimeout(() => {
    answer(`ANSWER to ${text}`);
    say({ type: 'result', is_error: false });
    log({ end: text });
  }, takes(text));
});
