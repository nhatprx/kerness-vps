// Settings, Telegram: keeps the page up to date and does what its buttons and switches say.

import { $, esc } from '../base/dom.mjs';
import { HOSTED } from '../base/hosted.mjs';
import { state } from '../base/pool-state.mjs';
import { uiConfirm } from '../base/question-dialog.mjs';
import { api } from '../base/server-api.mjs';
import { copy, toast } from '../base/toast.mjs';
import { telegramHtml } from './telegram-view.mjs';

const box = $('#tgBox');
let telegram = null, timer = null, drawn = '';

export function openTelegram() {
  drawn = '';
  load();
}
async function load() {
  clearTimeout(timer);
  try {
    telegram = await api('/api/telegram');
    draw();
  } catch (e) {
    if (!telegram) box.innerHTML = `<div class="callout warn">${esc(e.message)}</div>`;
  }
  const shown = $('#settingsModal').classList.contains('on') && !box.hidden;
  if (shown) timer = setTimeout(load, telegram?.link ? 1500 : 4000);
}
function draw() {
  const key = JSON.stringify([telegram, state?.up, Math.floor(Date.now() / 60000)]);
  const typingToken = !telegram.bot && !telegram.error && $('#tgToken')?.value;
  if (key === drawn || typingToken) return;
  drawn = key;
  box.innerHTML = telegramHtml(telegram);
}
function redraw() {
  drawn = '';
  draw();
}

async function act(action, body = {}) {
  try {
    telegram = await api(`/api/telegram/${action}`, body);
    if (action === 'test') toast('Test message sent');
  } catch (e) {
    toast(e.message);
  }
  redraw();
  load();
}
async function connect(button) {
  const token = $('#tgToken').value;
  button.disabled = true;
  button.textContent = 'Checking…';
  try {
    telegram = await api('/api/telegram/connect', { token });
    redraw();
    load();
  } catch (e) {
    toast(e.message);
    button.disabled = false;
    button.textContent = 'Connect';
  }
}
const DISCONNECT = {
  title: 'Disconnect Telegram?',
  // VPS Control: nothing was added to any settings there.
  message: HOSTED ? 'Answers stop arriving, and the bot token is removed from the VPS. The bot itself stays; delete it with @BotFather.'
    : 'Answers stop arriving, and the bot token and what Agent Pool added for it to the settings of Claude Code and '
    + 'your editors are removed from this computer. '
    + 'The bot itself stays; delete it with @BotFather.',
  ok: 'Disconnect',
  danger: true,
};
async function disconnect() {
  if (telegram.linked && !(await uiConfirm(DISCONNECT))) return;
  act('disconnect');
}
const BUTTONS = {
  open: () => window.open(telegram.link, '_blank', 'noopener'),
  copy: () => copy(telegram.link),
  connect,
  disconnect,
  test: () => act('test'),
};

box.addEventListener('click', e => {
  const b = e.target.closest('[data-tg]');
  if (b) BUTTONS[b.dataset.tg](b);
});
box.addEventListener('change', e => {
  const on = e.target.checked, { tgo: option, tgf: chat } = e.target.dataset;
  if (option) act('options', { [option]: on });
  else if (e.target.matches('[data-tgsend]')) act('follow', { send: on });
  else if (e.target.matches('[data-tgall]')) act('follow', { all: on });
  else if (chat) act('follow', { id: chat, on });
});
box.addEventListener('keydown', e => { if (e.key === 'Enter' && e.target.id === 'tgToken') $('[data-tg=connect]').click(); });
