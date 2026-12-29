// Agent Pool with a fake Telegram and an upstream that says nothing, and two made-up chats that went through it.
import assert from 'node:assert/strict';
import { join } from 'node:path';
import { isolatedEnv, startApp } from './app-server.mjs';
import { stopAll, throwawayFolder } from './cleanup.mjs';
import { silentUpstream } from './fake-api.mjs';
import { fakeTelegram } from './fake-telegram.mjs';
import { claudeTranscript, codexTranscript } from './transcript-lines.mjs';
import { until } from './wait.mjs';

export const CLAUDE_CHAT = '11111111-1111-4111-8111-111111111111';
export const CODEX_CHAT = '22222222-2222-7222-8222-222222222222';
const UNKNOWN_CHAT = '33333333-3333-4333-8333-333333333333';
export const DEVICE_KEY = 'apd-inference-key-1';

function poolConfig(upstream) {
  const account = (id, name, extra = {}) => ({
    id, name, type: 'oauth', accessToken: `t${id}`, refreshToken: 'r', expiresAt: Date.now() + 9e8, upstream, ...extra,
  });
  return {
    proxy: { apiKey: 'tc-test-key-123456', clientKeys: [{ name: 'dev', key: DEVICE_KEY, scope: 'inference' }] },
    upstream,
    accounts: [account('a', 'A'), account('c', 'C', { provider: 'codex', accountId: 'x' })],
  };
}

/** A request of a chat through the proxy, which is how the bot learns about it. */
export function request(world, session, codex) {
  const path = codex ? '/backend-api/codex/responses' : '/v1/messages';
  const body = codex ? { model: 'gpt-5.5-codex', input: [] }
    : { model: 'claude-opus-5-5', max_tokens: 1, messages: [{ role: 'user', content: 'hi' }] };
  return fetch(world.app.proxyUrl + path, {
    method: 'POST',
    headers: { 'content-type': 'application/json', [codex ? 'session-id' : 'x-claude-code-session-id']: session },
    body: JSON.stringify(body),
  }).then(r => r.text());
}

export async function botWorld(t) {
  const open = [];
  t.after(async () => {
    for (const close of open.reverse()) await close();
    await stopAll();
  });
  const dir = throwawayFolder(), env = isolatedEnv(dir), data = join(dir, 'data');
  const tg = await fakeTelegram(), upstream = await silentUpstream();
  open.push(tg.close, upstream.close);
  const app = await startApp({ data, env, config: poolConfig(upstream.url), telegram: tg.url });
  open.push(app.close);
  await app.startProxy();
  const world = {
    data, tg, app,
    claude: claudeTranscript(env.CLAUDE_CONFIG_DIR, CLAUDE_CHAT),
    codex: codexTranscript(env.CODEX_HOME, CODEX_CHAT),
    until: (what, check, ms = 9000) => until(what, check, ms),
    state: () => app.api('/api/telegram'),
    text: pattern => tg.texts().find(text => pattern.test(text)),
  };
  await request(world, CLAUDE_CHAT);
  await request(world, CODEX_CHAT, true);
  await request(world, UNKNOWN_CHAT);
  const refused = await fetch(`${app.proxyUrl}/teamclaude/chats`, { headers: { 'x-api-key': DEVICE_KEY } });
  assert.equal(refused.status, 403, 'device keys cannot list chats');
  return world;
}
