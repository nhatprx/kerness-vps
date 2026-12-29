// The automatic account order: last calls, what counts as one, and that the order holds still.
//   node --test test/auto-order.test.mjs

import assert from 'node:assert/strict';
import { describe, test } from 'node:test';
import { autoOrder, group, lastCall, LAST_CALL } from '../src/server/auto-order.mjs';

const MIN = 60_000, HOUR = 60 * MIN, DAY = 24 * HOUR;
const NOW = Date.UTC(2026, 11, 23, 7);
const THRESHOLD = 0.98;

// Used shares, and the time until each reset.
const account = (name, h5, h5In, d7, d7In, x = {}) => ({
  name: `${name}@example.com`, type: 'oauth', live: { active: false, status: 'active' },
  quota: { h5, h5Reset: h5In == null ? null : NOW + h5In, d7, d7Reset: d7In == null ? null : NOW + d7In }, ...x,
});
const inUse = { live: { active: true, status: 'active' } };
const order = (list, now = NOW, threshold = THRESHOLD) =>
  autoOrder(list, { threshold, now }).map(a => a.name.split('@')[0]);
const first = (...args) => order(...args)[0];
const calls = (a, now = NOW) => lastCall(a, THRESHOLD, now) !== Infinity;

// The case that was reported: "team" has 6 % left for 11 more minutes, the week of "week" ends in 21.
const reported = () => [
  account('week', 0.49, 281 * MIN, 0.54, 21 * MIN),
  account('team', 0.92, 11 * MIN, 0.71, 33 * HOUR, inUse),
  account('third', 0.31, 271 * MIN, 0.18, 68 * HOUR),
  account('fresh', 0.02, 191 * MIN, 0, 165 * HOUR),
  account('fifth', 0.07, 161 * MIN, 0.49, 111 * HOUR),
];
const plain = (x = {}) => account('plain', 0.2, 4 * HOUR, 0.3, 3 * DAY, x);

describe('the reported case', () => {
  test('the 5-hour window that is about to reset goes first, then the week that is', () => {
    assert.deepEqual(order(reported()).slice(0, 2), ['team', 'week']);
  });

  test('minute by minute: team until its reset, week until its reset, then neither', () => {
    let list = reported();
    const seen = [];
    for (let m = 0; m <= 40; m++) {
      list = autoOrder(list, { threshold: THRESHOLD, now: NOW + m * MIN });
      list.forEach((a, i) => { a.live = { active: i === 0, status: 'active' }; });
      const name = list[0].name.split('@')[0];
      if (seen.at(-1)?.[1] !== name) seen.push([m, name]);
    }
    assert.deepEqual(seen, [[0, 'team'], [11, 'week'], [21, 'third']]);
  });

  test('week follows at once when team is used up early', () => {
    const list = reported();
    list[1].quota.h5 = THRESHOLD;
    assert.equal(first(list), 'week');
    assert.equal(order(list).at(-1), 'team');
  });
});

describe('what gets a last call', () => {
  test('two last calls: the earliest reset first, whatever is left', () => {
    const list = [account('later', 0.1, 25 * MIN, 0.1, 2 * DAY, inUse), account('sooner', 0.9, 20 * MIN, 0.9, 6 * DAY)];
    assert.deepEqual(order(list), ['sooner', 'later']);
  });

  test('it starts half an hour before the reset', () => {
    assert.equal(calls(account('a', 0.5, LAST_CALL, 0.5, DAY)), true);
    assert.equal(calls(account('a', 0.5, LAST_CALL + 1, 0.5, DAY)), false);
  });

  test('a trifle is not worth moving to, but an account in use finishes it', () => {
    const rest = (h5, x) => account('rest', h5, 10 * MIN, 0.9, 6 * DAY, x);
    assert.equal(first([rest(0.95), plain(inUse)]), 'rest');
    assert.equal(first([rest(0.955), plain(inUse)]), 'plain');
    assert.equal(first([rest(0.975, inUse), plain()]), 'rest');
  });

  test('exactly at the stop rule there is nothing left, also when the rule is lower', () => {
    const at = h5 => account('at', h5, 10 * MIN, 0.5, DAY, inUse);
    assert.deepEqual([group(at(0.98), THRESHOLD, NOW), calls(at(0.98))], [1, false]);
    assert.equal(first([at(0.98), plain()]), 'plain');
    assert.equal(first([at(0.8), plain()], NOW, 0.8), 'plain');
    assert.equal(first([at(0.8), plain()], NOW, 0.9), 'at');
  });

  test('none when the weekly quota is used up, or nearly', () => {
    assert.equal(first([account('spent', 0.5, 10 * MIN, 0.98, DAY, inUse), plain()]), 'plain');
    assert.equal(calls(account('nearly', 0.5, 10 * MIN, 0.97, DAY)), false);
  });

  test('a subscription that ends is the end of the week too', () => {
    const endsAt = new Date(NOW + 20 * MIN).toISOString();
    const ending = account('ending', 0.5, 4 * HOUR, 0.5, 5 * DAY, { endsAt });
    assert.equal(first([plain(inUse), ending]), 'ending');
    assert.equal(calls({ ...ending, endsAt: new Date(NOW - MIN).toISOString() }), false, 'an end in the past says nothing');
    assert.equal(calls({ ...ending, endsAt: 'soon' }), false);
  });

  test('none without figures or with resets already past', () => {
    const none = [
      { name: 'bare@example.com' }, { name: 'null@example.com', quota: null, live: null },
      account('unknown', null, null, null, null), account('unread', null, 10 * MIN, null, 10 * MIN),
      account('past', 0.5, -MIN, 0.5, -MIN), account('now', 0.5, 0, 0.5, 0),
    ];
    for (const a of none) assert.equal(calls(a), false, a.name);
    assert.deepEqual(order(none), none.map(a => a.name.split('@')[0]), 'equals keep their order');
  });

  test('a used-up 5-hour window past its reset can serve, and its week can have a last call', () => {
    const a = account('back', 0.98, -MIN, 0.5, 10 * MIN);
    assert.equal(group(a, THRESHOLD, NOW), 0);
    assert.equal(first([plain(inUse), a]), 'back');
  });
});

test('accounts that cannot serve, API keys and disabled ones stay behind, last call or not', () => {
  const last = (name, x) => account(name, 0.5, 5 * MIN, 0.5, 5 * MIN, x);
  const list = [
    last('off', { disabled: true }), last('key', { type: 'apikey' }),
    last('error', { live: { active: true, status: 'error' } }), plain(),
  ];
  assert.deepEqual(order(list), ['plain', 'error', 'key', 'off']);
});

describe('no flapping', () => {
  // One account serves; the first in the order takes over, as the engine does it.
  function serve(list, minutes, perMinute) {
    const turns = [];
    for (let m = 0; m < minutes; m++) {
      const now = NOW + m * MIN;
      list = autoOrder(list, { threshold: THRESHOLD, now });
      const a = list[0], q = a.quota;
      list.forEach(x => { x.live = { active: x === a, status: 'active' }; });
      if (q.h5Reset <= now) Object.assign(q, { h5: 0, h5Reset: now + 5 * HOUR });
      q.h5 += perMinute;
      q.d7 += perMinute / 8;
      if (turns.at(-1) !== a.name) turns.push(a.name);
    }
    return turns.map(n => n.split('@')[0]);
  }

  test('each last call is one turn, and nobody comes back within the hour', () => {
    assert.deepEqual(serve(reported(), 60, 0.001), ['team', 'week', 'third']);
    assert.deepEqual(serve(reported(), 60, 0.01), ['team', 'week', 'third']);
  });

  test('two last calls at the same minute do not take turns', () => {
    const twins = [account('one', 0.5, 20 * MIN, 0.5, 3 * DAY), account('two', 0.5, 20 * MIN, 0.5, 3 * DAY)];
    assert.deepEqual(serve(twins, 19, 0.002), ['one']);
  });
});
