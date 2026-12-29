// On a server Telegram tells what the pool does and changes the pool, but nobody writes to agents through it.
import { after, before, test } from 'node:test';
import assert from 'node:assert/strict';
import { existsSync, readFileSync, readdirSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { fakeTelegram, OWNER, TOKEN } from './support/fake-telegram.mjs';
import { ACCOUNT, hostedWorld, POOL_KEY } from './support/hosted-world.mjs';
import { until } from './support/wait.mjs';

let w, tg;
const saved = () => JSON.parse(readFileSync(join(w.data, 'telegram.json'), 'utf8'));
before(async () => {
  tg = await fakeTelegram();
  w = await hostedWorld({
    config: { proxy: { apiKey: POOL_KEY }, accounts: [ACCOUNT, { ...ACCOUNT, id: 'id-b', name: 'b@example.com', refreshToken: 'refresh-b' }] },
    env: { AP_TELEGRAM_API: tg.url },
    // As the original leaves it, with everything allowed.
    prepare: ({ data }) => {
      writeFileSync(join(data, 'telegram.json'), JSON.stringify({
        token: TOKEN, bot: 'pool_bot', chatId: OWNER, chatName: 'me', send: true, all: true, control: true, prompts: true,
      }));
    },
  });
  await w.up();
});
after(async () => {
  await w?.close();
  tg?.close();
});
const answerTo = async (text, pattern) => {
  const from = tg.nextMessage;
  tg.say(text);
  return until(`an answer to ${text}`, () => tg.find(pattern, from), 20_000, () => tg.all().map(m => m.text).join('\n--\n'));
};

test('what the original had turned on is off, and cannot be turned on', async () => {
  const { body } = await w.get('/api/telegram');
  assert.deepEqual([body.linked, body.control, body.prompts], [true, false, false]);
  for (const option of ['control', 'prompts']) {
    const r = await w.post('/api/telegram/options', { [option]: true });
    assert.equal(r.status, 409);
    assert.match(r.body.error, /cannot be written to from here/);
  }
  assert.equal((await w.post('/api/telegram/options', { alerts: false })).body.alerts, false);
  assert(!saved().control && !saved().prompts);
});

test('no settings of Claude Code or of an editor are written', () => {
  for (const name of ['claude', 'codex', 'programs']) assert.equal(existsSync(join(w.dir, name)), false, name);
  assert.deepEqual(readdirSync(w.home, { recursive: true, withFileTypes: true }).filter(f => f.isFile()).map(f => f.name), []);
  assert(!readdirSync(w.data).some(name => name.startsWith('claude-in-editor') || name === 'telegram-hook.json'), readdirSync(w.data).join(' '));
});

test('a message goes to nobody, and the bot says why', async () => {
  const m = await answerTo('do something', /cannot be written to from here/);
  assert.match(m.text, /they run on your other devices/);
});

test('the pool can be seen and changed', async () => {
  const m = await answerTo('/accounts', /^Accounts/);
  assert(JSON.stringify(m.reply_markup).includes('b@example.com'));
  const proxy = await answerTo('/proxy', /^Proxy/), press = label => {
    const b = proxy.reply_markup.inline_keyboard.flat().find(x => label.test(x.text));
    assert(b, `${label} in ${JSON.stringify(proxy.reply_markup)}`);
    tg.press(b.callback_data, proxy.id);
  };
  press(/^Stop the proxy/);
  await until('the question', () => /^Stop the proxy\?/.test(proxy.text));
  press(/^Stop it/);
  await w.up(false);
  await until('the answer', () => /^The proxy is off now/.test(proxy.text));
  press(/^Start the proxy/);
  await w.up();
});
