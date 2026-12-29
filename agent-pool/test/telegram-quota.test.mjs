// The quota commands of the Telegram bot: the text for each state an account can be in, then the commands and
// Refresh through the app itself, in a throwaway folder, with stand-ins for Telegram and for the providers.
//   node --test test/telegram-quota.test.mjs

import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { createServer } from 'node:http';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { after, before, describe, test } from 'node:test';
import { createQuotaAlerts } from '../src/server/quota-alerts.mjs';
import { createQuota, quotaPages } from '../src/server/telegram-quota.mjs';

const ROOT = resolve(import.meta.dirname, '..');
const MIN = 60_000, HOUR = 60 * MIN, DAY = 24 * HOUR;
const NOW = new Date(2026, 11, 23, 14, 5).getTime();      // a Wednesday
const measured = at => ({ h5At: at, d7At: at, sonnetAt: at, fableAt: at, seenAt: at });
const quota = (x = {}) => ({
  h5: 0.429, h5Reset: NOW + 130 * MIN, d7: 0.61, d7Reset: NOW + 3 * DAY + 4 * HOUR, sonnet: null, fable: null,
  ...measured(NOW - 30_000), ...x,
});
const account = (name, x = {}) => ({
  name, type: 'oauth', provider: 'anthropic', live: { active: false, status: 'active', unavailable: null, error: null },
  quota: quota(), quotaSource: 'live', ...x,
});
const using = { active: true, status: 'active', unavailable: null, error: null };
const barred = (unavailable, x = {}) => ({ active: false, status: 'active', unavailable, error: null, ...x });
const view = (accounts, x = {}) => ({ up: true, settings: { threshold: 98 }, stopped: [], accounts, ...x });
const text = (o, only) => quotaPages(o, only, NOW).join('\n=====\n');
const one = (name, x) => text(view([account(name, x)]));

describe('the text', () => {
  test('state first, then the accounts of each provider', () => {
    const o = view([
      account('codex@example.com', { provider: 'codex', live: using }),
      account('max@example.com', { live: using, quota: quota({ fable: 0.12, fableReset: NOW + 2 * DAY }) }),
    ]);
    assert.equal(text(o), [
      '**Quota** · at 14:05', '**Claude**: max@example.com in use.', '**Codex**: codex@example.com in use.', '',
      '**CLAUDE** · 1 account', '', '**max@example.com** · in use', '5-hour: 42% used, resets in 2h 10m (16:15)',
      'Week: 61% used, resets in 3d 4h (Sat 18:05)', 'Fable, week: 12% used, resets in 2d (Fri 14:05)', '',
      '**CODEX** · 1 account', '', '**codex@example.com** · in use', '5-hour: 42% used, resets in 2h 10m (16:15)',
      'Week: 61% used, resets in 3d 4h (Sat 18:05)',
    ].join('\n'));
    assert.match(text(o, 'claude'), /^\*\*Claude quota\*\*/);
    assert.doesNotMatch(text(o, 'claude'), /codex/i);
    assert.doesNotMatch(text(o, 'codex'), /claude|max@/i);
  });
  test('a stopped provider says until when, and has no account in use', () => {
    const stopped = [{ provider: 'anthropic', accounts: ['a'], until: NOW + 200 * MIN }];
    const t = text(view([account('a', { live: { ...using, unavailable: 'quota' } })], { stopped }));
    assert.match(t, /\*\*Claude\*\* is stopped: out of quota until 17:25 \(3h 20m left\)\./);
    assert.match(t, /\*\*a\*\* · out of quota\n/);
    assert.match(text(view([account('a')], { stopped: [{ ...stopped[0], until: null }] })), /is stopped: out of quota\./);
    assert.match(one('a'), /\*\*Claude\*\*: no account in use\./);
  });
  test('what keeps an account from working is said in words, without its details', () => {
    assert.match(one('a', { disabled: true, live: barred('disabled') }), /\*\*a\*\* · off\n/);
    assert.match(one('a', { live: barred('exhausted') }), /· out of quota\n/);
    assert.match(one('a', { live: barred('cordoned') }), /· paused\n/);
    assert.match(one('a', { live: barred('capped') }), /· at the limit you set\n/);
    assert.match(one('a', { live: barred('a reason of tomorrow') }), /· paused\n/);
    assert.match(one('a', { mirrored: true }), /· not signed in, see Agent Pool\n/);
    const until = new Date(NOW + 12 * MIN).toISOString();
    assert.match(one('a', { live: barred('throttled', { rateLimitedUntil: until }) }), /· limited until 14:17 \(12m left\)\n/);
    const failed = one('a', { live: barred('error', { status: 'error', error: 'token sk-1 refused by proxy.example.com' }) });
    assert.match(failed, /· error, see Agent Pool\n/);
    assert.doesNotMatch(failed, /sk-1|proxy\.example/);
  });
  test('nothing else about an account is sent', () => {
    const secret = { id: 'id-1', email: 'other@example.com', routing: 'socks5h://proxy.example.com', tier: 'Max' };
    assert.doesNotMatch(one('a', secret), /id-1|other@|proxy\.|Max/);
  });
  test('an API key has no quota', () => {
    const t = one('key', { type: 'apikey', quota: null });
    assert.match(t, /\*\*key\*\*\nAPI key: has no quota$/);
  });
  test('not measured is never 0%, and a measured 0 is', () => {
    assert.match(one('a', { quota: null }), /\*\*a\*\*\nNot measured yet$/);
    assert.match(one('a', { quota: quota({ h5: null, h5Reset: null }) }), /5-hour: no figure yet\nWeek: 61%/);
    assert.match(one('a', { quota: quota({ h5: 0 }) }), /5-hour: 0% used/);
    assert.match(one('a', { quota: quota({ h5: 1, h5Reset: null }) }), /5-hour: 100% used\n/);
  });
  test('a window past its reset does not show its old value', () => {
    const past = { h5: 0.99, h5Reset: NOW - 1, sonnet: 0.5, sonnetReset: NOW - 1 };
    const t = one('a', { live: null, quotaSource: 'saved', quota: quota(past) });
    assert.match(t, /5-hour: has reset, not measured since\nWeek: 61%/);
    assert.doesNotMatch(t, /99%|Sonnet|out of quota/);
  });
  test('proxy off: said so, with the last known figures and their age', () => {
    const saved = { live: null, quotaSource: 'saved' };
    const accounts = [
      account('a', { ...saved, quota: quota(measured(NOW - 3 * HOUR)) }),
      account('b', { ...saved, quota: quota({ ...measured(null), d7: 0.99 }) }),
      account('c', { ...saved, cordoned: true }), account('d', { live: null, quota: null, quotaSource: null }),
    ];
    const t = text(view(accounts, { up: false }));
    assert.match(t, /The proxy is off\. These are the last known figures\./);
    assert.match(t, /Last known figures, measured 3h ago\n\n\*\*b\*\* · out of quota\n/);
    assert.match(t, /Last known figures, of unknown age\n\n\*\*c\*\* · paused\n/);
    assert.match(t, /\*\*d\*\*\nNot measured yet$/);
    assert.doesNotMatch(t, /in use/);
    assert.match(text(view(accounts)), /The proxy does not answer right now\./);
  });
  test('old figures say so with the proxy on too', () => {
    assert.match(one('a', { quota: quota(measured(NOW - 2 * DAY)) }), /Measured 2d ago$/);
    assert.doesNotMatch(one('a'), /[Mm]easured/);
  });
  test('the age is that of the oldest figure shown', () => {
    const saved = x => one('a', { live: null, quotaSource: 'saved', quota: quota(x) });
    assert.match(one('a', { quota: quota({ h5At: NOW - 3 * HOUR }) }), /Measured 3h ago$/);
    assert.match(saved({ h5At: NOW - 3 * HOUR }), /measured 3h ago$/);
    assert.match(saved({ fable: 0.2, fableAt: NOW - 5 * HOUR }), /measured 5h ago$/);
    assert.match(saved({ fableAt: NOW - 5 * HOUR }), /measured just now$/, 'not shown, so not counted');
    assert.match(saved({ h5At: NOW - 5 * HOUR, h5Reset: NOW - 1 }), /measured just now$/, 'past its reset');
    assert.match(saved({ h5At: null }), /of unknown age$/);
    assert.match(saved({ h5Reset: NOW - 1, d7Reset: NOW - 1 }), /Week: has reset, not measured since$/, 'no figure, no age');
  });
  test('every whole percent is shown as it is, here and in the alerts', () => {
    for (let i = 0; i <= 100; i++) assert.match(one('a', { quota: quota({ h5: i / 100 }) }), new RegExp(`5-hour: ${i}% used`));
    assert.match(one('a', { quota: quota({ h5: 0.429 }) }), /5-hour: 42% used/);
    // With a threshold this low each of them is an event of its own.
    for (let i = 1; i <= 100; i++) {
      const check = createQuotaAlerts(), at = h5 => check([account('a', { quota: { h5 } })], { threshold: 0.01 });
      at(0);
      const what = i >= 98 ? `is used up (${i}%).` : `is at ${i}%, the limit you set for switching.`;
      assert.deepEqual(at(i / 100), [`**a**: 5-hour quota ${what}`]);
    }
  });
  test('rounding does not move an alert', () => {
    const check = createQuotaAlerts(), at = h5 => check([account('a', { quota: { h5 } })]);
    assert.deepEqual([at(0), at(0.8999), at(0.9), at(0.9799), at(0.98)].map(l => l.length), [0, 0, 1, 0, 1]);
  });
  test('another threshold is no reset, and only what is used is called used up', () => {
    const check = createQuotaAlerts(), at = (h5, threshold) => check([account('a', { quota: { h5 } })], { threshold });
    at(0.5, 0.7);
    assert.deepEqual(at(0.72, 0.7), ['**a**: 5-hour quota is at 72%, the limit you set for switching.']);
    assert.deepEqual(at(0.72, 0.98), []);
    at(0.99, 0.98);
    assert.deepEqual(at(0.02, 0.98), ['**a**: 5-hour quota has reset.']);
  });
  test('two accounts of one name have alerts of their own', () => {
    const check = createQuotaAlerts();
    const at = (one, two) => check([account('a', { id: '1', quota: { h5: one } }), account('a', { id: '2', quota: { h5: two } })]);
    at(0.99, 0.1);
    assert.deepEqual(at(0.99, 0.1), []);
  });
  test('accounts that are signed out or refused are not called out of quota', () => {
    const stopped = [{ provider: 'anthropic', accounts: ['a'], until: null, unusable: true }], check = createQuotaAlerts();
    assert.match(text(view([account('a')], { stopped })), /\*\*Claude\*\* is stopped: the chosen accounts cannot be used \(signed out or refused\)\./);
    check([account('a')]);
    assert.deepEqual(check([account('a')], { stopped }), ['Claude requests are stopped. Cannot be used (signed out or refused): a.']);
  });
  test('no accounts: what to do', () => {
    assert.equal(text(view([])), 'There are no accounts yet. Add one in Agent Pool: Add account.');
    assert.match(text(view([account('a')]), 'codex'), /^There are no Codex accounts yet\./);
  });
  test('thirty accounts with long names: pages that Telegram takes, no account cut or lost', () => {
    const names = Array.from({ length: 30 }, (_, i) => `${i}-${'rất dài '.repeat(40)}`);
    const pages = quotaPages(view(names.map(n => account(n, { quota: quota({ sonnet: 0.1, fable: 0.2 }) }))), 'all', NOW);
    assert.ok(pages.length > 1);
    pages.forEach((p, i) => {
      assert.ok(p.length < 4096);
      assert.match(p, new RegExp(`page ${i + 1} of ${pages.length}\\n`));
      assert.equal(p.match(/^\*\*\d+-/gm).length, p.match(/^Fable, week: 20% used$/gm).length);
    });
    assert.equal(pages.join('\n').match(/^\*\*\d+-/gm).length, 30);
    assert.match(pages[1], /accounts, continued/);
  });
  test('a name cannot carry formatting', () => {
    assert.match(one('a**b`c`\n[x](https://example.com)'), /^\*\*abc \[x\] \(https:\/\/example\.com\)\*\*$/m);
  });
});

describe('Refresh', () => {
  const setup = (edit = async () => {}, overview = async () => view([account('a')])) => {
    const sent = [];
    return { sent, quota: createQuota({ overview, send: (t, extra) => sent.push({ t, extra }), edit }) };
  };
  test('only the commands are taken', async () => {
    const { quota: q, sent } = setup();
    for (const t of ['/quotas', '/codex-review', 'quota', 'see /quota', '/clear']) assert.equal(await q.command(t), false, t);
    for (const t of ['/quota', '/Quota@pool_bot', '/quota  codex', '/claude now']) assert.equal(await q.command(t), true, t);
    const data = sent.map(m => m.extra.reply_markup.inline_keyboard.at(-1)[0].callback_data);
    assert.deepEqual(data, ['quota:all:0:new', 'quota:all:0:new', 'quota:codex:0:new', 'quota:claude:0:new']);
  });
  test('quick taps look once and change once', async () => {
    let looks = 0, edits = 0;
    const look = async () => {
      looks++;
      return view([account('a')]);
    };
    const { quota: q } = setup(async () => { edits++; }, look);
    assert.deepEqual(await q.press('quota:all:0:new', 7), {});
    assert.match((await q.press('quota:all:0:new', 7)).notice, /a moment ago/);
    assert.deepEqual(await q.press('quota:all:9:page', 8), {}, 'another message, a page that is gone');
    assert.deepEqual([looks, edits], [1, 2]);
  });
  test('a failed change does not hold back the next tap, an unchanged one does', async () => {
    let tries = 0;
    const failing = (code, message) => setup(() => {
      tries++;
      return Promise.reject(Object.assign(new Error(message), { code }));
    }).quota;
    const broken = failing(502, 'Bad Gateway');
    for (let i = 0; i < 2; i++) assert.match((await broken.press('quota:all:0:new', 5)).notice, /^Not updated/);
    assert.equal(tries, 2);
    const same = failing(400, 'Bad Request: message is not modified');
    assert.match((await same.press('quota:all:0:new', 5)).notice, /Nothing has changed/);
    assert.match((await same.press('quota:all:0:new', 5)).notice, /a moment ago/);
    assert.equal(tries, 3);
  });
  test('what Telegram may answer', async () => {
    const press = (code, message, x) => setup(() => Promise.reject(Object.assign(new Error(message), { code, ...x }))).quota;
    assert.match((await press(400, 'Bad Request: message is not modified').press('quota:all:0:new', 1)).notice, /Nothing has changed/);
    assert.match((await press(400, "message can't be edited").press('quota:all:0:new', 1)).notice, /can no longer be changed/);
    const slow = press(429, 'Too Many Requests', { retryAfter: 120 });
    assert.match((await slow.press('quota:all:0:new', 1)).notice, /Not updated/);
    assert.match((await slow.press('quota:all:0:page', 1)).notice, /Try again in 2m/);
  });
  test('accounts that cannot be read', async () => {
    const { quota: q, sent } = setup(undefined, async () => { throw new Error('/secret/path'); });
    await q.command('/quota');
    assert.match(sent[0].t, /^The quota could not be read/);
    assert.match((await q.press('quota:all:0:new', 1)).notice, /could not be read/);
  });
});

// ── through the app ──
const pause = ms => new Promise(r => setTimeout(r, ms));
async function until(what, look) {
  for (const t = Date.now(); Date.now() - t < 20_000; await pause(50)) {
    const v = await look();
    if (v) return v;
  }
  throw new Error(`timed out: ${what}`);
}
const listen = server => new Promise(r => server.listen(0, '127.0.0.1', () => r(server.address().port)));
async function freePort() {
  const s = createServer(), port = await listen(s);
  await new Promise(r => s.close(r));
  return port;
}

describe('the bot', () => {
  const TOKEN = `123456789:${'A'.repeat(35)}`, data = mkdtempSync(join(tmpdir(), 'agent-pool-quota-'));
  const messages = new Map(), answers = [], calls = [];
  let updates = [], nextUpdate = 1, app, api, upstreamCalls = 0;
  const say = (words, chat = 42) => updates.push({
    update_id: nextUpdate++,
    message: { chat: { id: chat, type: 'private' }, from: { username: 'u' }, text: words, date: Math.floor(Date.now() / 1000) },
  });
  const press = (button, id, chat = 42) => updates.push({
    update_id: nextUpdate++, callback_query: { id: 'q', data: button, message: { message_id: id, chat: { id: chat } } },
  });
  const newest = () => [...messages.values()].at(-1);
  async function reply(words) {
    const n = messages.size;
    say(words);
    return until(`an answer to ${words}`, () => messages.size > n && newest());
  }
  const methods = {
    getMe: () => ({ username: 'pool_bot' }), getWebhookInfo: () => ({ url: '' }), getMyName: () => ({ name: 'Pool' }),
    async getUpdates() {
      for (let i = 0; i < 10 && !updates.length; i++) await pause(50);
      return updates.splice(0);
    },
    sendMessage(b) {
      const id = messages.size + 100;
      messages.set(id, { id, ...b });
      return { message_id: id };
    },
    editMessageText(b) {
      const m = messages.get(b.message_id);
      if (m.text === b.text) throw new Error('Bad Request: message is not modified');
      return Object.assign(m, b);
    },
    answerCallbackQuery: b => answers.push(b.text || ''),
  };
  async function body(req) {
    let b = '';
    for await (const d of req) b += d;
    return b;
  }
  const telegram = createServer(async (req, res) => {
    const method = req.url.split('/').pop(), b = JSON.parse(await body(req) || '{}');
    calls.push([method, b]);
    try { res.end(JSON.stringify({ ok: true, result: await methods[method]?.(b) ?? true })); } catch (e) {
      res.end(JSON.stringify({ ok: false, error_code: 400, description: e.message }));
    }
  });
  const upstream = createServer((req, res) => {
    upstreamCalls++;
    res.writeHead(500).end();
  });

  before(async () => {
    const at = `http://127.0.0.1:${await listen(upstream)}`, bot = `http://127.0.0.1:${await listen(telegram)}`;
    const ui = await freePort(), port = await freePort(), home = join(data, 'home');
    mkdirSync(home);
    const oauth = { type: 'oauth', accessToken: 'secret-token', refreshToken: 'secret-refresh', expiresAt: Date.now() + 9e8, upstream: at };
    const accounts = [{ id: 'a', name: 'max-01@example.com' },
      { id: 'b', name: 'codex-01@example.com', provider: 'codex', accountId: 'x' }];
    const config = {
      proxy: { port, apiKey: 'tc-test-key-123456' }, upstream: at, autoUpdate: false, accounts: accounts.map(a => ({ ...oauth, ...a })),
    };
    writeFileSync(join(data, 'agent-pool.json'), JSON.stringify(config));
    const now = Date.now(), figures = {
      unified5h: 0.42, unified5hReset: now + 2 * HOUR, unified5hSeenAt: now - 3 * HOUR,
      unified7d: 0.61, unified7dReset: now + 2 * DAY, unified7dSeenAt: now - 5 * MIN,
    };
    const saved = { quota: [{ id: 'a', name: 'max-01@example.com', quota: figures }] };
    writeFileSync(join(data, 'agent-pool.state.json'), JSON.stringify(saved));
    app = spawn(process.execPath, [join(ROOT, 'src/server/server.mjs')], {
      env: {
        ...process.env, HOME: home, USERPROFILE: home, CLAUDE_CONFIG_DIR: join(home, 'claude'), CODEX_HOME: join(home, 'codex'), DEMO: '',
        AP_DATA_DIR: data, UI_PORT: String(ui), TC_PORT: String(port), AP_TELEGRAM_API: bot,
      },
      stdio: ['ignore', 'ignore', 'inherit', 'ipc'],
    });
    const url = `http://127.0.0.1:${ui}`;
    const page = await until('the page', () => fetch(url).then(r => r.text()).catch(() => null));
    const headers = { 'x-ui-token': page.match(/const TOKEN = '([^']+)'/)[1], 'content-type': 'application/json' };
    api = async (path, b) => (await fetch(url + path, { method: b ? 'POST' : 'GET', headers, body: b && JSON.stringify(b) })).json();
    const { link } = await api('/api/telegram/connect', { token: TOKEN });
    say(`/start ${link.split('=')[1]}`);
    await until('the link', () => messages.size);
  });
  after(async () => {
    if (app?.connected) app.send({ type: 'shutdown' });
    if (app) await Promise.race([new Promise(r => app.on('exit', r)), pause(5000)]);
    app?.kill();
    for (const s of [telegram, upstream]) { s.close(); s.closeAllConnections(); }
    rmSync(data, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 });
  });

  test('the commands are in the menu', async () => {
    const [, menu] = await until('the menu', () => calls.find(([m]) => m === 'setMyCommands'));
    for (const c of ['quota', 'claude', 'codex']) assert.ok(menu.commands.some(x => x.command === c), c);
  });
  test('proxy off, no chat open, writing to agents off', async () => {
    const all = await reply('/quota');
    assert.match(all.text, /The proxy is off\.[^]*max-01@example\.com[^]*42% used[^]*measured 3h ago/);
    assert.match(all.text, /codex-01@example\.com<\/b>\nNot measured yet$/);
    assert.doesNotMatch(all.text, /secret|127\.0\.0\.1|<code>/);
    assert.doesNotMatch((await reply('/claude')).text, /codex/i);
    assert.doesNotMatch((await reply('/quota codex')).text, /max-01/);
    assert.match((await reply('/codex')).text, /^<b>Codex quota<\/b>/);
  });
  test('Refresh changes the message in place, once', async () => {
    const m = await reply('/quota'), button = m.reply_markup.inline_keyboard.at(-1)[0].callback_data, n = messages.size;
    await api('/api/proxy/start', {});
    await until('the proxy', async () => (await api('/api/overview')).up);
    await pause(3100);
    const edits = () => calls.filter(([k]) => k === 'editMessageText').length;
    const before = upstreamCalls, told = answers.length, had = edits();
    press(button, m.id, 666);
    for (let i = 0; i < 4; i++) press(button, m.id);
    await until('four answers', () => answers.length === told + 4);
    assert.doesNotMatch(messages.get(m.id).text, /proxy is off/);
    assert.equal(messages.get(m.id).reply_markup.inline_keyboard.at(-1)[0].callback_data, button);
    assert.equal(edits(), had + 1);
    assert.equal(answers.at(-1), 'Updated a moment ago.');
    await pause(3100);
    press(button, m.id);
    await until('the last answer', () => answers.length === told + 5);
    assert.ok(['', 'Nothing has changed.'].includes(answers.at(-1)));
    await reply('/quota');
    assert.equal(messages.size, n + 1);
    assert.equal(upstreamCalls, before, 'nothing is asked of a provider');
  });
  test('a stranger gets nothing', async () => {
    const n = messages.size;
    say('/quota', 666);
    await pause(500);
    assert.equal(messages.size, n);
  });
});
