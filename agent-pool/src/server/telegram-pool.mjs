// The pool from Telegram: /pool, /accounts, /proxy and /settings. Each answers with one message that is edited while
// the user taps about. Changing something needs writing to agents to be on; reading does not.

import { CHANGES } from './telegram-pool-changes.mjs';
import { createPoolMessages } from './telegram-pool-message.mjs';
import { VIEWS } from './telegram-pool-views.mjs';
import { cleanError } from './telegram-pool-words.mjs';

export const POOL_COMMANDS = [
  ['pool', 'See the state of the pool'], ['accounts', 'Use, order or turn off accounts'],
  ['proxy', 'Start or stop the proxy'], ['settings', 'Change how accounts are used'],
];
const FIRST = { pool: 'home', accounts: 'accounts', proxy: 'proxy', settings: 'settings' };
const COMMAND = /^\/(pool|accounts|proxy|settings)(?:@\w+)?(?=\s|$)/i;     // not a path, such as /settings/app.js
const MAX_WAITING = 20, MAX_TICKS = 20, MAX_LINE_MS = 60_000;
const LATE = 'That was sent a while ago, when Agent Pool could not be reached, so nothing was done. Send it again if you still want it.';
const WAITED = 'That tap had to wait too long for others before it, so nothing was done. Tap again if you still want it.';
const BUSY = 'Still busy with what you tapped before.';
const NOT_TAKEN = 'It is saved, but the running proxy did not confirm that it took it over. '
  + 'Stop the proxy and start it again in /proxy. If that does not help, look at the app.';

/**
 * @param call a method of the Bot API. chat: the linked chat, or null. control: whether Telegram may change things.
 * @param actions gives what createPoolActions() returns
 */
export function createPoolPanel({ call, chat, control, actions, staleSeconds }) {
  const ticks = new Map();        // message id -> ids of the accounts chosen in it for the stop rule, not yet saved
  const { send, show, progress, answer } = createPoolMessages({ call, chat, control,
    moved: (from, to) => { if (ticks.has(from)) ticks.set(to, new Set(ticks.get(from))); } });
  let line = Promise.resolve(), waiting = 0;

  // One thing after the other, beside the bot's own work: starting the proxy takes seconds.
  const failed = e => console.error(`Telegram, pool: ${cleanError(e.message)}`);
  function later(fn) {
    waiting++;
    line = line.then(fn).catch(failed).finally(() => { waiting--; });
  }
  function ticksOf(id, set) {
    if (!ticks.has(id)) ticks.set(id, new Set(set));
    if (ticks.size > MAX_TICKS) ticks.delete(ticks.keys().next().value);
    return ticks.get(id);
  }
  async function open(to, name, arg, say) {
    const s = await actions().overview();
    if (!s.settings) return show(to, { title: 'Agent Pool', lines: ['Its settings could not be read. Look at the app.'], rows: [], say });
    if (name === 'rule') ticks.delete(to.id);       // opened anew: as it is set
    const view = name === 'rule' || name === 'ticks' ? VIEWS.rule(s, control(), arg, ticksOf(to.id, s.settings.stop.accounts))
      : (Object.hasOwn(VIEWS, name) ? VIEWS[name] : VIEWS.home)(s, control(), arg);
    return show(to, { ...view, say: say || view.say });
  }

  /** @returns {{ done: boolean, say: string }} */
  async function change(to, verb, key, value) {
    const ctx = { pool: actions(), ticks, notTaken: false, progress: title => progress(to, title) };
    try {
      const say = await CHANGES[verb][0](ctx, key, value, to.id);
      return { done: true, say: ctx.notTaken ? NOT_TAKEN : say };
    } catch (e) { return { done: false, say: `Not done: ${cleanError(e.message)}` }; }
  }
  async function act(to, data, at, answered) {
    const [, verb, key = '', value = ''] = data.split(':');
    if (to.chat !== chat()) return;
    if (verb === 'v') return open(to, key, value);
    if (!Object.hasOwn(CHANGES, verb)) return open(to, 'home', '', 'That button is from another version of Agent Pool.');
    const late = await answered || (Date.now() - at > MAX_LINE_MS ? WAITED : null);
    // Looked at again here: it may have been unlinked, or the option turned off, while this waited.
    if (to.chat !== chat()) return;
    const { done, say } = late ? { done: false, say: late } : control() ? await change(to, verb, key, value)
      : { done: false, say: 'Nothing was changed.' };
    const [view, arg] = CHANGES[verb][1](key, value, done);
    return open(to, view, arg, say);
  }

  return {
    wants: text => COMMAND.test(text),
    owns: data => String(data || '').startsWith('pool:'),
    command(text, date) {
      const to = { chat: chat() }, view = FIRST[text.match(COMMAND)[1].toLowerCase()];
      if (waiting >= MAX_WAITING) call('sendMessage', { chat_id: to.chat, text: `${BUSY} Send it again in a moment.` }).catch(failed);
      else if (date && Date.now() / 1000 - date > staleSeconds) later(() => send('sendMessage', { chat_id: to.chat, text: LATE }));
      else later(() => open(to, view));
    },
    /** Answered at once, which tells whether it came in time, and done when it is its turn. */
    press(q) {
      const to = { chat: q.message.chat.id, id: q.message.message_id }, at = Date.now(), full = waiting >= MAX_WAITING;
      const answered = answer(q.id, full ? `${BUSY} Tap again in a moment.` : '');
      if (!full) later(() => act(to, String(q.data), at, answered));
    },
  };
}
