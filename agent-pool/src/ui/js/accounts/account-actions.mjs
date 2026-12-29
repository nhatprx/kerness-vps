// What the switches and buttons on the page of one account do.

import { $ } from '../base/dom.mjs';
import { HOSTED } from '../base/hosted.mjs';
import { state } from '../base/pool-state.mjs';
import { uiConfirm, uiPrompt } from '../base/question-dialog.mjs';
import { run } from '../base/run-command.mjs';
import { localDay } from '../base/text-format.mjs';
import { closeDetails } from './account-details.mjs';
import { moveAccount } from './account-order.mjs';
import { selectedAccount } from './chosen-account.mjs';

function moveBy(a, step) {
  const i = state.accounts.indexOf(a);
  moveAccount(i, i + step);
}
/**
 * Runs a command on one account. The engine is told the name, or the id where the name could mean another account or an
 * option. The name is shown in any case.
 */
function tell(verb, a, ...more) {
  const bare = x => x.name.trim().toLowerCase();
  const shared = state.accounts.filter(x => bare(x) === bare(a)).length > 1;
  const called = a.id && (shared || a.name.startsWith('-')) ? a.id : a.name;
  run([verb, called, ...more], [verb, a.name, ...more]);
}
async function release(a) {
  const message = `Unpin every conversation held by "${a.name}". They move to other accounts on their next request.`;
  if (await uiConfirm({ title: 'Release conversations', message, ok: 'Release' })) tell('release', a);
}
async function remove(a) {
  const message = `"${a.name}" will be deleted from Agent Pool, with its token. This cannot be undone.`;
  if (!(await uiConfirm({ title: 'Remove account', message, ok: 'Remove', danger: true }))) return;
  closeDetails();
  tell('remove', a);
}
async function rename(a) {
  const { name } = a;
  const validate = v => {
    if (!v) return 'Enter a name';
    return v === name ? 'This is the current name' : null;
  };
  const input = { value: name, validate };
  const v = await uiPrompt({ title: 'Rename account', message: `New name for "${name}".`, ok: 'Rename', input });
  if (!v || v === name) return;
  tell('rename', a, v);
}
async function setEnd(a) {
  const isDay = v => /^\d{4}-\d{2}-\d{2}$/.test(v) && !isNaN(Date.parse(v));
  const input = {
    value: localDay(a.endsAt) || '',
    placeholder: 'YYYY-MM-DD',
    validate: v => (isDay(v) ? null : 'Use the form YYYY-MM-DD, e.g. 2027-01-31'),
  };
  const message = 'The day this account stops being usable. After it, rotation skips the account.';
  const v = await uiPrompt({ title: 'End date', message, input });
  if (v) tell('ends', a, v);
}
async function setProxy(a) {
  const isProxy = v => /^(https?|socks5h?|socks4a?):\/\/\S+$/i.test(v);
  const input = {
    value: '',
    placeholder: 'socks5h://user:pass@host:1080',
    validate: v => (isProxy(v) ? null : 'Use a URL like socks5h://host:1080 or http://host:8080'),
  };
  const v = await uiPrompt({ title: 'Own proxy', message: 'Send this account\'s requests through a proxy of its own.', input });
  if (v) tell('routing', a, v);
}
async function clearProxy(a) {
  const message = `"${a.name}" will send its requests directly again.`;
  if (await uiConfirm({ title: 'Remove own proxy', message, ok: 'Remove proxy' })) tell('routing', a, 'none');
}

const ACTIONS = {
  'move-up': a => moveBy(a, -1),
  'move-down': a => moveBy(a, 1),
  switch: a => tell('switch', a),
  relogin: a => {
    closeDetails();
    const claude = HOSTED ? '--token' : '--oauth';       // VPS Control: the browser is on another computer
    run(['login', a.provider === 'codex' ? '--codex' : claude, '--name', a.name]);
  },
  release,
  remove,
  rename,
  ends: setEnd,
  'ends-clear': a => tell('ends', a, '--clear'),
  routing: setProxy,
  'routing-check': a => tell('routing', a, '--check'),
  'routing-clear': clearProxy,
};

$('#detail').addEventListener('click', e => {
  const b = e.target.closest('button[data-a]'), a = selectedAccount();
  if (b && a) ACTIONS[b.dataset.a](a);
});
$('#detail').addEventListener('change', e => {
  const a = selectedAccount(), on = e.target.checked;
  if (!a) return;
  if (e.target.dataset.d === 'enabled') tell(on ? 'enable' : 'disable', a);
  if (e.target.dataset.d === 'cordon') tell(on ? 'cordon' : 'uncordon', a);
});
