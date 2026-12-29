// The Add account page: choose a way, fill in what it needs, wait for the sign-in, see the result.

import { $, $$ } from '../base/dom.mjs';
import { appendTerm } from '../base/command-output.mjs';
import { HOSTED } from '../base/hosted.mjs';
import { loadOverview } from '../base/pool-state.mjs';
import { answerJob, jobStream, killJob, startJob } from '../base/server-api.mjs';
import { copy, toast } from '../base/toast.mjs';
import { KINDS } from './sign-in-kinds.mjs';

const STEPS = { choose: 0, form: 1, run: 1, done: 2 };   // which of the three bars is reached
// `job` is the one the wizard follows; `opening` counts the closings, to tell a start that answers too late.
// `pasted` is how much of `out` was there when something was pasted, or null.
const wizard = { step: 'choose', kind: null, job: null, opening: 0, out: '', keySent: false, failed: false, pasted: null };

function showStep(step) {
  wizard.step = step;
  const kind = KINDS[wizard.kind], retry = step === 'done' && wizard.failed, hasButtons = step === 'form' || retry;
  for (const el of $$('.wz')) el.classList.toggle('on', el.dataset.step === step);
  $$('.steps span').forEach((el, i) => el.classList.toggle('on', i <= STEPS[step]));
  $('#drawer h3').textContent = step === 'choose' ? 'Add account' : `Add account · ${kind.title}`;
  $('#wzBack').hidden = step !== 'form';
  $('#drawer .drawer-foot').hidden = !hasButtons;
  $('#wzNext').hidden = !hasButtons;
  $('#wzNext').textContent = step === 'done' ? 'Try again' : (kind?.next || 'Start');
  if (step === 'form') showForm(kind);
  validate();   // every step, so that none keeps the button as a form left it
}
function showForm(kind) {
  for (const el of $$('[data-for]')) el.hidden = el.dataset.for !== wizard.kind;
  $('#wzHint').hidden = !kind.hint;
  $('#wzHint').textContent = kind.hint || '';
  setTimeout(() => $('[data-for]:not([hidden]) input')?.focus(), 50);
}
function validate() {
  $('#wzNext').disabled = wizard.step === 'form' && !KINDS[wizard.kind].valid();
}

export const addAccountOpen = () => $('#drawer').classList.contains('on');
export function openAddAccount() {
  wizard.kind = null;
  wizard.failed = false;
  $('#wzKey').value = '';
  $('#wzName').value = '';
  showStep('choose');
  $('#drawer').classList.add('on');
}
export function closeAddAccount() {
  if (wizard.job) killJob(wizard.job);
  wizard.job = null;
  wizard.opening++;
  $('#drawer').classList.remove('on');
}

function begin() {
  if (KINDS[wizard.kind].form) showStep('form');
  else start();
}
async function start() {
  const kind = KINDS[wizard.kind], args = kind.args();
  wizard.out = '';
  wizard.keySent = false;
  wizard.pasted = null;
  $('#wzPasteNote').hidden = true;
  $('#wzPasteLabel').textContent = kind.paste || 'Paste the code the sign-in page shows';
  $('#wzPaste').placeholder = kind.example || '';
  $('#wzWaitText').textContent = kind.wait;
  $('#wzLinkBox').hidden = true;
  $('#wzPasteBox').hidden = true;
  $('#wzPaste').value = '';
  showStep('run');
  const { opening } = wizard;
  let job;
  try {
    job = await startJob(args);
  } catch (e) {
    if (opening === wizard.opening) finish(false, e.message);
    return;
  }
  if (opening === wizard.opening) wizard.job = job.id;
  else killJob(job.id);   // the drawer was closed meanwhile: nobody waits for it
  follow(job.id);
}
// Only the current job reaches the wizard. Any job may have added an account, so its end is always followed.
function follow(id) {
  const stream = jobStream(id);
  stream.onmessage = ev => {
    const m = JSON.parse(ev.data), current = wizard.job === id;
    if (m.t && current) readOutput(m.t);
    if (!('exit' in m)) return;
    stream.close();
    if (current) {
      wizard.job = null;
      finish(m.exit === 0);
    }
    loadOverview();
  };
}
const send = text => answerJob(wizard.job, text).catch(e => toast(e.message));

// The command talks to a terminal: find the link it prints, and what it asks for.
function readOutput(text) {
  wizard.out += text;
  const url = (wizard.out.match(/https:\/\/[^\s<>"']+/g) || []).find(u => /oauth|authorize|login|auth/i.test(u));
  if (url) {
    $('#wzLink').href = url;
    $('#wzLinkBox').hidden = false;
  }
  if (/paste/i.test(text) && /code|callback|address/i.test(wizard.out)) {
    $('#wzPasteBox').hidden = false;
    $('#wzPaste').focus();
    tellRefusal();
  }
  if (wizard.kind !== 'api' || wizard.keySent || !/API key:/i.test(wizard.out)) return;
  wizard.keySent = true;
  send($('#wzKey').value.trim());
  $('#wzKey').value = '';
}
// VPS Control: what was pasted for Codex was not taken when the command asks again. The line before its question says why.
function tellRefusal() {
  const why = wizard.pasted === null ? null : wizard.out.slice(wizard.pasted).match(/^\s*(\S[^\n]*)\nPaste [^\n]*$/);
  if (!why) return;
  wizard.pasted = null;
  $('#wzPasteNote').textContent = why[1];
  $('#wzPasteNote').hidden = false;
  $('#wzWaitText').textContent = KINDS[wizard.kind].wait;
}
function finish(ok, error) {
  wizard.failed = !ok;
  const added = (wizard.out.match(/(?:Added|Updated|Imported|Saved)[^\n]*/i) || [])[0] || '';
  $('#wzIco').textContent = ok ? '✓' : '✕';
  $('#wzIco').className = ok ? 'big-ico' : 'big-ico bad';
  const badCode = HOSTED && wizard.pasted !== null;
  $('#wzTitle').textContent = ok ? 'Account added' : badCode ? 'That code did not work' : 'Could not add the account';
  $('#wzMsg').textContent = ok ? added : (error || 'See the details below.');
  $('#wzLog2').hidden = ok;
  $('#wzLog2').textContent = '';
  if (!ok) appendTerm($('#wzLog2'), wizard.out);
  showStep('done');
}

$('#btnAdd').onclick = () => (addAccountOpen() ? closeAddAccount() : openAddAccount());
$('#btnCloseDrawer').onclick = closeAddAccount;
$('#kinds').onclick = e => {
  const b = e.target.closest('.kind');
  if (!b) return;
  wizard.kind = b.dataset.k;
  begin();
};
$('#wzBack').onclick = () => showStep('choose');
$('#wzNext').onclick = () => {
  if (wizard.step !== 'done') return start();
  wizard.failed = false;
  begin();
};
for (const field of [$('#wzKey'), $('#wzName')]) {
  field.oninput = validate;
  field.onkeydown = e => { if (e.key === 'Enter' && !$('#wzNext').disabled) $('#wzNext').click(); };
}
$('#wzCopyLink').onclick = () => copy($('#wzLink').href);
$('#wzPasteSend').onclick = async () => {
  const v = $('#wzPaste').value.trim();
  if (!v || !wizard.job) return;
  wizard.pasted = wizard.out.length;
  $('#wzPasteNote').hidden = true;
  $('#wzWaitText').textContent = 'Checking the code…';       // VPS Control: first, as the answer may say more
  await send(v);
  $('#wzPaste').value = '';
};
$('#wzPaste').onkeydown = e => { if (e.key === 'Enter') $('#wzPasteSend').click(); };
