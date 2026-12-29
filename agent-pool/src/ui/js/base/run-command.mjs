// Runs commands of the engine as jobs of the server and shows what they print.

import { $ } from './dom.mjs';
import { appendTerm, hideOutput, jobState, showOutput, termClear, termCmd, termExit, termNote } from './command-output.mjs';
import { loadOverview } from './pool-state.mjs';
import { uiConfirm } from './question-dialog.mjs';
import { answerJob, jobStream, killJob, startJob } from './server-api.mjs';
import { toast } from './toast.mjs';

let currentJob = null, stream = null;   // the command that is followed

// Quick account changes report with a toast; their output opens only if they fail.
const QUIET = new Set(['enable', 'disable', 'cordon', 'uncordon', 'switch', 'release', 'remove', 'rename', 'ends', 'routing']);

function refused(label, error) {
  toast(error.message);
  termCmd(label);
  appendTerm($('#term'), `${error.message}\n`);
  termExit('refused');
  jobState('fail', label);
  showOutput();
}
function ended(code, label, quiet) {
  termExit(code);
  jobState(code === 0 ? 'ok' : 'fail');
  if (quiet && code === 0) toast(`Done: ${label}`);
  else if (quiet) showOutput();
  stream.close();
  stream = null;
  unfollow();
  loadOverview();
}
function unfollow() {
  currentJob = null;
  $('#stdinBar').hidden = true;
}
const STILL_RUNNING = {
  title: 'A command is still running',
  message: 'Stop following it and run the new one? The running command keeps going in the background.',
  ok: 'Run new command',
};

/** @param shown the command as the user reads it, where it tells the engine an id */
export async function run(args, shown = args) {
  if (currentJob && !(await uiConfirm(STILL_RUNNING))) return;
  stream?.close();
  const quiet = QUIET.has(args[0]) && !args.includes('--check');
  termClear();
  if (!quiet) showOutput();
  const label = shown.map(a => (/\s/.test(a) ? JSON.stringify(a) : a)).join(' ');
  let job;
  try { job = await startJob(args); } catch (e) { return refused(label, e); }
  currentJob = job.id;
  jobState('run', label);
  termCmd(label);
  $('#stdinBar').hidden = false;
  stream = jobStream(job.id);
  stream.onmessage = ev => {
    const m = JSON.parse(ev.data);
    if (m.t) appendTerm($('#term'), m.t);
    if ('exit' in m) ended(m.exit, label, quiet);
  };
  stream.onerror = () => { if (stream?.readyState === EventSource.CLOSED) unfollow(); };
}

// Runs a command, collects its output in #term, resolves with its exit code.
export async function execWait(args) {
  const job = await startJob(args), label = args.join(' ');
  termCmd(label);
  jobState('run', label);
  return new Promise(resolve => {
    const es = jobStream(job.id);
    es.onmessage = ev => {
      const m = JSON.parse(ev.data);
      if (m.t) appendTerm($('#term'), m.t);
      if (!('exit' in m)) return;
      es.close();
      termExit(m.exit);
      jobState(m.exit === 0 ? 'ok' : 'fail');
      resolve(m.exit);
    };
    es.onerror = () => { if (es.readyState === EventSource.CLOSED) resolve(-1); };
  });
}

// Closing the dialog cancels the command it is following, like closing the Add account page does.
export function closeOutput() {
  if (currentJob) killJob(currentJob);
  hideOutput();
}
$('#btnCloseOut').onclick = closeOutput;

async function sendStdin() {
  const text = $('#stdin').value;
  if (!currentJob) return;
  await answerJob(currentJob, text).catch(e => toast(e.message));
  termNote(text ? '‹sent›' : '‹Enter›');
  $('#stdin').value = '';
}
$('#btnSend').onclick = sendStdin;
$('#stdin').onkeydown = e => { if (e.key === 'Enter') sendStdin(); };
