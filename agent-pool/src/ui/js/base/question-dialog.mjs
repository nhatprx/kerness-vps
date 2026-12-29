// In-page replacement for confirm() and prompt(): a promise of true or false, or of the text or null.

import { $ } from './dom.mjs';

let open = null;   // { ok, cancel } of the dialog that is shown

function fill({ title, message, code, ok, cancel, danger, input }) {
  $('#dlgTitle').textContent = title;
  $('#dlgMsg').textContent = message;
  $('#dlgMsg').hidden = !message;
  $('#dlgCode').textContent = code;
  $('#dlgCode').hidden = !code;
  $('#dlgIco').hidden = !danger;
  $('#dlgOk').textContent = ok;
  $('#dlgOk').className = danger ? 'danger' : 'primary';
  $('#dlgCancel').textContent = cancel;
  $('#dlgErr').hidden = true;
  $('#dlgInput').hidden = !input;
  if (!input) return;
  $('#dlgInput').value = input.value ?? '';
  $('#dlgInput').placeholder = input.placeholder ?? '';
}
function show(on) {
  $('#dlg').classList.toggle('on', on);
  $('#dlgBackdrop').classList.toggle('on', on);
}
function focusFirst({ danger, input }) {
  if (!input) return $(danger ? '#dlgCancel' : '#dlgOk').focus();
  $('#dlgInput').focus();
  $('#dlgInput').select();
}
const problem = (input, v) => {
  if (input.validate) return input.validate(v);
  return v ? null : 'Enter a value';
};

function ask({ message = '', code = '', ok = 'OK', cancel = 'Cancel', danger = false, input = null, title }) {
  const question = { title, message, code, ok, cancel, danger, input };
  return new Promise(resolve => {
    fill(question);
    const finish = v => {
      show(false);
      open = null;
      resolve(v);
    };
    open = {
      ok() {
        if (!input) return finish(true);
        const v = $('#dlgInput').value.trim(), bad = problem(input, v);
        if (!bad) return finish(v);
        $('#dlgErr').textContent = bad;
        $('#dlgErr').hidden = false;
        $('#dlgInput').focus();
      },
      cancel: () => finish(input ? null : false),
    };
    show(true);
    setTimeout(() => focusFirst(question), 30);
  });
}
export const uiConfirm = question => ask(question);
export const uiPrompt = question => ask({ ok: 'Save', ...question, input: question.input || {} });

$('#dlgOk').onclick = () => open?.ok();
$('#dlgCancel').onclick = () => open?.cancel();
$('#dlgBackdrop').onclick = () => open?.cancel();
$('#dlgInput').addEventListener('input', () => { $('#dlgErr').hidden = true; });

// Capture phase: while a dialog is open it owns Enter / Esc, so the modal underneath stays open.
document.addEventListener('keydown', e => {
  if (!open) return;
  const enter = e.key === 'Enter' && document.activeElement !== $('#dlgCancel');
  if (e.key !== 'Escape' && !enter) return;
  e.preventDefault();
  e.stopImmediatePropagation();
  if (enter) open.ok();
  else open.cancel();
}, true);
