// What /pool, /accounts, /proxy and /settings show in Telegram: the state of the pool in; a title, lines and rows
// of buttons out. Nothing here changes anything. Buttons carry the value to set, never "the other one".

import {
  CHECKS, SPREAD_KEYS, THRESHOLDS, awakeText, capital, checkText, keyOf, kindOf, notUsable, onOff, plain, providerName, proxyText, ruleText,
  runKey, sessions, spreadAbout, spreadName, spreadOf, stateOf, stoppedText, usageOf,
} from './telegram-pool-words.mjs';

const PAGE = 10;
const APP_ONLY = 'Only in the app: adding, signing in, renaming or removing accounts, API keys, remote access, the Telegram options, '
  + 'editors, rules, model routes and updates.';

const button = (text, data) => ({ text, callback_data: `pool:${data}` });
const go = (text, view) => button(text, `v:${view}`);

/** One page of the accounts as buttons, with the way to its neighbours. */
function paged(list, page, view, row) {
  const pages = Math.max(1, Math.ceil(list.length / PAGE)), at = Math.min(Math.max(0, Number(page) || 0), pages - 1);
  const from = at * PAGE, shown = list.slice(from, from + PAGE);
  const nav = [at > 0 && go('Previous', `${view}:${at - 1}`), at < pages - 1 && go('Next', `${view}:${at + 1}`)].filter(Boolean);
  const note = pages > 1 ? `Page ${at + 1} of ${pages}, ${list.length} accounts.` : false;
  return { at, from, shown, note, rows: [...shown.map((a, i) => [row(a, from + i)]), nav] };
}

function home(s) {
  const halted = new Set(s.stopped.map(x => x.provider));
  const using = s.accounts.filter(a => a.live?.active && !halted.has(a.provider));
  return {
    title: 'Agent Pool',
    lines: [
      proxyText(s), ...s.stopped.map(stoppedText), ...using.map(a => `${providerName(a.provider)} uses ${plain(a.name)}.`), '',
      `Auto order: ${onOff(s.autoOrder)}`, `Keep awake: ${awakeText(s)}`, `Switch threshold: ${s.settings.threshold}%`,
      `Spread sessions: ${spreadName(spreadOf(s.settings))}`, `Stop when out of quota: ${ruleText(s.settings)}`, '', APP_ONLY,
    ],
    rows: [[go('Accounts', 'accounts'), go('Settings', 'settings')], [go('Proxy', 'proxy'), go('Refresh', 'home')]],
  };
}

function accounts(s, control, page) {
  const p = paged(s.accounts, page, 'accounts', (a, i) => go(`${i + 1}. ${plain(a.name, 50)}`, `account:${keyOf(a)}`));
  const about = (a, i) => [
    `${p.from + i + 1}. ${plain(a.name)}`, `    ${[kindOf(a), stateOf(a), usageOf(a)].filter(Boolean).join(', ')}`,
  ];
  const order = s.autoOrder ? 'The order is set automatically.' : 'The top one is used first.';
  return {
    title: 'Accounts',
    lines: s.accounts.length ? [order, p.note, '', ...p.shown.flatMap(about), '', 'Tap one to open it.']
      : ['There are none yet. Add one in the app.'],
    rows: [...p.rows, [go('Pool', 'home'), go('Refresh', `accounts:${p.at}`)]],
  };
}

function accountChanges(s, a, i) {
  const key = keyOf(a), last = s.accounts.length;
  const place = n => button(`Move to place ${n}`, `place:${key}:${n}`);
  return [
    !notUsable(s, a) ? [button('Use it now', `use:${key}`)] : [],
    [a.disabled ? button('Turn on', `on:${key}`) : button('Turn off', `off:${key}`)],
    [a.cordoned ? button('Take new conversations again', `open:${key}`) : button('Take no new conversations', `close:${key}`)],
    // Its own place is i + 1: to the top, one up, one down.
    s.autoOrder ? [] : [i > 1 && place(1), i > 0 && place(i), i < last - 1 && place(i + 2)].filter(Boolean),
  ];
}
function account(s, control, key) {
  const i = s.accounts.findIndex(a => keyOf(a) === key), a = s.accounts[i];
  if (!a) return { ...accounts(s, control, 0), say: 'That account is no longer in the pool.' };
  return {
    title: plain(a.name),
    lines: [
      `${kindOf(a)}, place ${i + 1} of ${s.accounts.length}`, stateOf(a) ? `Now: ${stateOf(a)}` : null, usageOf(a) || null, '',
      s.autoOrder && 'The order is set automatically. Turn auto order off in /settings to move accounts.',
      notUsable(s, a) && `It cannot be put to use now: ${notUsable(s, a)}`,
    ],
    rows: [
      ...(control ? accountChanges(s, a, i) : []),
      [go('All accounts', `accounts:${Math.floor(i / PAGE)}`), go('Refresh', `account:${key}`)],
    ],
  };
}

function proxy(s, control) {
  const change = s.managed ? [go('Stop the proxy', 'stop')] : s.up ? [] : [button('Start the proxy', 'start')];
  return {
    title: 'Proxy',
    lines: [
      proxyText(s), s.up && !s.managed && 'It was started outside Agent Pool, so it can only be stopped there.',
      !s.up && 'Agents that use Agent Pool get no answers until it is started.',
    ],
    rows: [control ? change : [], [go('Pool', 'home'), go('Refresh', 'proxy')]],
  };
}

function stop(s, control) {
  if (!s.managed) return proxy(s, control);
  const n = s.sessions?.active;
  const lost = n == null ? 'How many sessions are active is not known right now.'
    : n ? `${sessions(n)} will lose the connection.` : 'No session is active right now.';
  return {
    title: 'Stop the proxy?',
    lines: [
      lost, 'Claude Code and Codex get no answers through Agent Pool until it is started again.', '',
      'You can start it again from here, as long as this computer is awake and the app is open. '
        + 'Keep awake ends with the proxy, so the computer may go to sleep.',
    ],
    rows: [control ? [button('Stop it', `stop:${runKey(s)}`)] : [], [go('Leave it on', 'proxy')]],
  };
}

function settings(s, control) {
  const st = s.settings, turn = (name, verb, on) => [button(`Turn ${name} ${onOff(!on)}`, `${verb}:${onOff(!on)}`)];
  const changes = [
    turn('auto order', 'auto', s.autoOrder), turn('prefer expiring quota', 'expiry', st.expiry),
    s.awake.supported ? turn('keep awake', 'awake', s.awake.wanted) : [],
    [go('Switch threshold', 'threshold'), go('Spread sessions', 'spread')], [go('Check quota', 'check'), go('Stop when out', 'rule')],
  ];
  return {
    title: 'Settings',
    lines: [
      `Auto order: ${onOff(s.autoOrder)}`, `Prefer expiring quota: ${onOff(st.expiry)}`, `Keep awake: ${awakeText(s)}`,
      `Switch threshold: ${st.threshold}%`, `Spread sessions: ${spreadName(spreadOf(st))}`, `Check quota: ${checkText(st.probe)}`,
      `Stop when out of quota: ${ruleText(st)}`,
      `Start 5-hour windows early: ${onOff(st.warmup > 0 || st.warmupSchedule)} (changed in the app only, as it spends quota)`,
    ],
    rows: [...(control ? changes : []), [go('Pool', 'home'), go('Refresh', 'settings')]],
  };
}

const back = [go('Back', 'settings')];
/** A setting with a few values to choose from. */
const choice = (title, lines, rows) => (s, control) => ({ title, lines: lines(s.settings), rows: [...(control ? rows : []), back] });
const threshold = choice('Switch threshold', st => [`Now ${st.threshold}%.`, 'At this much used, the pool moves on to the next account.'],
  [THRESHOLDS.slice(0, 4), THRESHOLDS.slice(4)].map(row => row.map(n => button(`${n}%`, `threshold:${n}`))));
const spread = choice('Spread sessions',
  st => [`Now ${spreadName(spreadOf(st))}.`, '', ...SPREAD_KEYS.map(k => `${capital(spreadName(k))}: ${spreadAbout(k)}`)],
  SPREAD_KEYS.map(k => [button(capital(spreadName(k)), `spread:${k}`)]));
const check = choice('Check quota',
  st => [`Now ${checkText(st.probe)}.`, 'How often the quota of each account is read. This spends no quota.'],
  Object.entries(CHECKS).map(([v, name]) => [button(capital(name), `check:${v}`)]));

/** The accounts to stop on are ticked first and then saved at once, as in the window. `ticked` holds their ids. */
function rule(s, control, page, ticked) {
  const list = s.accounts.filter(a => a.id), n = list.filter(a => ticked.has(a.id)).length;
  const tick = (a, at) => ticked.has(a.id) ? button(`Chosen: ${plain(a.name, 45)}`, `untick:${keyOf(a)}:${at}`)
    : button(plain(a.name, 45), `tick:${keyOf(a)}:${at}`);
  const p = paged(list, page, 'ticks', (a, i) => tick(a, Math.floor(i / PAGE)));
  const save = !n ? [] : [
    [button('Save: stop when all chosen are out', 'rule:all')], [button('Save: stop when any chosen is out', 'rule:any')],
  ];
  const off = s.settings.stop.mode === 'off' ? [] : [button('Turn it off', 'rule:off')];
  return {
    title: 'Stop when out of quota',
    lines: [
      `Now: ${ruleText(s.settings)}.`,
      'The pool then stops answering, until the quota resets, instead of moving on to accounts you did not choose. '
        + 'Claude and Codex are checked separately.', '',
      control && `${n} chosen here. Nothing changes until you tap Save.`, p.note,
    ],
    rows: control ? [...p.rows, ...save, off, back] : [back],
  };
}

export const VIEWS = { home, accounts, account, proxy, stop, settings, threshold, spread, check, rule };
