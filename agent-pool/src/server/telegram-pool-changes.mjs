// What the buttons of telegram-pool-views.mjs change. Each goes the way the window's changes go (pool-actions.mjs),
// and returns what to say once the state, read again, shows it. Otherwise it throws with what to say.
//
// ctx: { pool: what createPoolActions() returns, ticks: message id -> ids chosen in it, progress: shows a line meanwhile,
//   notTaken: set when a change is stored but the running proxy did not take it over }

import {
  CHECKS, SPREAD_KEYS, THRESHOLDS, checkText, keyOf, notUsable, onOff, plain, runKey, spreadName, spreadOf,
} from './telegram-pool-words.mjs';

const START_MS = 15_000, STOP_MS = 12_000;
const GONE = 'that account is no longer in the pool.', AS_IT_WAS = 'it is as it was.', NOT_OFFERED = 'that choice is no longer offered.';
const pause = ms => new Promise(r => { setTimeout(r, ms); });

async function find(ctx, key) {
  const s = await ctx.pool.overview(), a = s.accounts.find(x => keyOf(x) === key);
  if (!a) throw new Error(GONE);
  return { s, a, name: plain(a.name) };
}
/** Notes when a change is stored but the running proxy goes on without it. */
const taken = (ctx, confirmed) => { if (confirmed === false) ctx.notTaken = true; };
async function engine(ctx, args) {
  const r = await ctx.pool.command(args);
  // Ended because it took too long: it stores first and then waits for the proxy, so what is stored tells.
  if (r.code === null) {
    taken(ctx, false);
    return r;
  }
  if (r.code !== 0) throw new Error(r.err || r.out);
  taken(ctx, !/did not reload/.test(r.err));
  return r;
}
/**
 * What the engine is told: the name, or the id where the name could mean another account (some commands do not look at
 * capitals) or an option. It is the name that shows in the engine's own words.
 */
function nameFor({ s, a }) {
  const bare = x => x.name.trim().toLowerCase();
  const shared = s.accounts.filter(x => bare(x) === bare(a)).length > 1;
  if (!shared && !a.name.startsWith('-')) return a.name;
  if (!a.id) throw new Error('its name cannot be told from another. Rename it in the app first.');
  return a.id;
}

// ── accounts ──
async function use(ctx, key) {
  const found = await find(ctx, key), name = nameFor(found);
  const why = notUsable(found.s, found.a);
  if (why) throw new Error(why);
  const { code, err } = await engine(ctx, ['switch', name]);
  if (code === null) throw new Error('the proxy does not answer right now.');      // nothing is stored for this one
  if (/will not route/.test(err)) return `${found.name} is chosen, but it cannot be used right now, so requests go to another account.`;
  if (!(await find(ctx, key)).a.live?.active) throw new Error('the pool still uses another account.');
  return `${found.name} is in use now.`;
}
/** A switch of an account. Run also when it stands as wanted: the proxy may not have taken it over the last time. */
const flag = (field, want, verb, said) => async (ctx, key) => {
  const found = await find(ctx, key);
  await engine(ctx, [verb, nameFor(found)]);
  if ((await find(ctx, key)).a[field] !== want) throw new Error(AS_IT_WAS);
  return `${found.name} ${said} ${found.a[field] === want ? 'already' : 'now'}.`;
};
async function place(ctx, key, value) {
  const { name } = await find(ctx, key), n = Number(value);
  const at = list => list.findIndex(x => keyOf(x) === key);
  let from;
  taken(ctx, await ctx.pool.setOrder(async () => {
    const list = (await ctx.pool.overview()).accounts;
    from = at(list);
    if (from < 0) throw new Error(GONE);
    if (!Number.isInteger(n) || n < 1 || n > list.length) throw new Error('the list is shorter now.');
    list.splice(n - 1, 0, ...list.splice(from, 1));
    return list.map(x => ({ index: x.index, name: x.name }));
  }));
  const now = at((await ctx.pool.overview()).accounts) + 1;
  return `${name} is in place ${now} ${from === now - 1 ? 'already' : 'now'}.`;
}

// ── proxy ──
async function until(ctx, ms, done) {
  const end = Date.now() + ms;
  let s = await ctx.pool.overview();
  while (!done(s) && Date.now() < end) {
    await pause(500);
    s = await ctx.pool.overview();
  }
  return s;
}
async function start(ctx) {
  const s = await ctx.pool.overview();
  if (s.up) return 'The proxy is on already.';
  if (!s.accounts.length) throw new Error('there is no account yet. Add one in the app.');
  const refused = await ctx.pool.startProxy();
  if (refused) throw new Error(refused);
  await ctx.progress('Starting the proxy');
  const after = await until(ctx, START_MS, x => x.up || !x.managed);
  if (!after.up) throw new Error('the proxy does not answer. Start it in the app to see why.');
  return 'The proxy is on now.';
}
async function stop(ctx, key) {
  const s = await ctx.pool.overview();
  if (!s.managed) return s.up ? 'The proxy was started outside Agent Pool, so it can only be stopped there.' : 'The proxy is off already.';
  if (runKey(s) !== key) throw new Error('the proxy was started again since you were asked. Tap Stop the proxy to be asked again.');
  const refused = await ctx.pool.stopProxy();
  if (refused) throw new Error(refused);
  await ctx.progress('Stopping the proxy');
  const after = await until(ctx, STOP_MS, x => !x.up && !x.managed);
  if (after.up || after.managed) throw new Error('the proxy is still running.');
  return 'The proxy is off now. Tap Start the proxy to turn it on again.';
}

// ── settings ──
/** `offered` guards the value, `read` tells what holds afterwards. */
const setting = (offered, change, read, said) => async (ctx, key, more) => {
  const value = more ? `${key}:${more}` : key;
  if (!offered.includes(value)) throw new Error(NOT_OFFERED);
  await change(ctx, value);
  if (read(await ctx.pool.overview()) !== value) throw new Error(AS_IT_WAS);
  return said(value);
};
const SWITCH = ['on', 'off'];
function spreadArgs(value) {
  const [mode, scoring] = value.split(':');
  return ['distribute', mode, ...(scoring ? ['--scoring', scoring] : [])];
}
const tick = want => async (ctx, key, page, id) => {
  const ticked = ctx.ticks.get(id);
  if (!ticked) throw new Error('what was chosen in this message is no longer known. It shows what is set now.');
  const { a } = await find(ctx, key);
  if (want) ticked.add(a.id);
  else ticked.delete(a.id);
  return '';
};
async function rule(ctx, mode, more, id) {
  if (!['off', 'all', 'any'].includes(mode)) throw new Error(NOT_OFFERED);
  const ticked = ctx.ticks.get(id);
  if (mode !== 'off' && !ticked) throw new Error('what was chosen in this message is no longer known. Choose the accounts again.');
  taken(ctx, await ctx.pool.setStopRule({ mode, accounts: mode === 'off' ? [] : [...ticked] }));
  const set = (await ctx.pool.overview()).settings.stop;
  if (set.mode !== mode) throw new Error(AS_IT_WAS);
  if (mode === 'off') return 'Stop when out of quota is off now.';
  return `Saved for ${set.accounts.length} account${set.accounts.length === 1 ? '' : 's'}.`;
}

/** What a button does, and the view that shows afterwards with what it is about. */
export const CHANGES = {
  use: [use, key => ['account', key]],
  place: [place, key => ['account', key]],
  on: [flag('disabled', false, 'enable', 'is turned on'), key => ['account', key]],
  off: [flag('disabled', true, 'disable', 'is turned off'), key => ['account', key]],
  close: [flag('cordoned', true, 'cordon', 'takes no new conversations'), key => ['account', key]],
  open: [flag('cordoned', false, 'uncordon', 'takes new conversations'), key => ['account', key]],
  start: [start, () => ['proxy']],
  stop: [stop, () => ['proxy']],
  auto: [setting(SWITCH, async (ctx, v) => taken(ctx, await ctx.pool.setAutoOrder(v === 'on')), s => onOff(s.autoOrder),
    v => `Auto order is ${v} now.`),
    () => ['settings']],
  awake: [setting(SWITCH, (ctx, v) => ctx.pool.setAwake(v === 'on'), s => onOff(s.awake.wanted), v => `Keep awake is ${v} now.`),
    () => ['settings']],
  expiry: [setting(SWITCH, (ctx, v) => engine(ctx, ['expiry', v]), s => onOff(s.settings.expiry),
    v => `Prefer expiring quota is ${v} now.`), () => ['settings']],
  threshold: [setting(THRESHOLDS.map(String), (ctx, v) => engine(ctx, ['threshold', v]), s => String(s.settings.threshold),
    v => `The switch threshold is ${v}% now.`), () => ['settings']],
  check: [setting(Object.keys(CHECKS), (ctx, v) => engine(ctx, ['probe', v]), s => String(s.settings.probe),
    v => v === '0' ? 'The quota is not checked by itself now.' : `The quota is checked ${checkText(v)} now.`), () => ['settings']],
  spread: [setting(SPREAD_KEYS, (ctx, v) => engine(ctx, spreadArgs(v)), s => spreadOf(s.settings),
    v => `Sessions are spread like this now: ${spreadName(v)}.`), () => ['settings']],
  tick: [tick(true), (key, page) => ['ticks', page]],
  untick: [tick(false), (key, page) => ['ticks', page]],
  // Not saved: what was chosen stays, to be saved again.
  rule: [rule, (mode, page, done) => [done ? 'rule' : 'ticks']],
};
