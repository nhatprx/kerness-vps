// The real proxy with "Start 5-hour windows early" on, for made-up accounts: which of them it sends a message.
import { chmodSync, mkdirSync, symlinkSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { throwawayFolder } from './cleanup.mjs';
import { engineWorld } from './engine-world.mjs';
import { ask, POOL_KEY } from './remote-world.mjs';

export const WIN = process.platform === 'win32' && 'the stand-in is a script, which Windows cannot run as claude.exe';
const FINDER = new URL('../../src/server/claude-program.mjs', import.meta.url).href;
const NEVER = 'http://127.0.0.1:9';        // what the user's own settings say: nothing listens there
const STAND_IN = `#!/usr/bin/env node
import { appendFileSync } from 'node:fs';
appendFileSync(process.env.HOME + '/args', JSON.stringify(process.argv.slice(2)) + '\\n');
const r = await fetch(process.env.ANTHROPIC_BASE_URL + '/v1/messages', { method: 'POST',
  headers: { 'content-type': 'application/json', 'x-api-key': process.env.ANTHROPIC_API_KEY, 'anthropic-version': '2023-06-01' },
  body: '{"model":"claude-haiku-4-5","max_tokens":1,"messages":[{"role":"user","content":"hi"}]}' });
await r.text();
process.exit(r.ok ? 0 : 1);
`;
const event = data => `event: ${data.type}\ndata: ${JSON.stringify(data)}\n\n`;
const USAGE = { input_tokens: 1, output_tokens: 1 };
const MESSAGE = { id: 'm', type: 'message', role: 'assistant', model: 'claude-haiku-4-5', content: [], usage: USAGE };
const REPLY = [
  { type: 'message_start', message: MESSAGE },
  { type: 'content_block_start', index: 0, content_block: { type: 'text', text: '' } },
  { type: 'content_block_delta', index: 0, delta: { type: 'text_delta', text: 'ok' } },
  { type: 'content_block_stop', index: 0 },
  { type: 'message_delta', delta: { stop_reason: 'end_turn' }, usage: { output_tokens: 1 } },
  { type: 'message_stop' },
].map(event).join('');

export const claude = (name, more = {}) => ({
  id: `id-${name}`, name, type: 'oauth', accessToken: `token-${name}`, refreshToken: 'made-up', expiresAt: Date.now() + 86_400_000,
  accountUuid: `uuid-${name}`, orgUuid: `org-${name}`, ...more,
});

/** A home in which only the extension of VS Code brings a Claude Code. */
export function homeWith(put) {
  const home = throwawayFolder(), bin = join(home, 'bin');
  const program = join(home, '.vscode', 'extensions', 'anthropic.claude-code-9.0.0', 'resources', 'native-binary');
  for (const dir of [bin, program, join(home, '.claude')]) mkdirSync(dir, { recursive: true });
  symlinkSync(process.execPath, join(bin, 'node'));
  writeFileSync(join(home, '.claude', 'settings.json'), JSON.stringify({ env: { ANTHROPIC_BASE_URL: NEVER } }));
  put(join(program, 'claude'));
  const own = { HOME: home, PATH: `${bin}:/usr/bin:/bin`, AGENT_POOL_CLAUDE_FINDER: FINDER, CLAUDE_CONFIG_DIR: join(home, '.claude') };
  return { home, own };
}
/** The stand-in in that home. */
export const standIn = () => homeWith(file => {
  writeFileSync(file, STAND_IN);
  chmodSync(file, 0o755);
});
export const inSeconds = n => Math.floor(Date.now() / 1000) + n;
/**
 * It looks every 2 seconds. `sent` is the token of each message, `row(id)` what it says about an account.
 * @param stated token => the headers about its quota that the answer has
 */
export async function started(t, own, accounts, stated = () => ({ '5h-utilization': '0.01', '5h-reset': inSeconds(18_000) })) {
  const sent = [];
  const answer = (req, res) => {
    const token = String(req.headers.authorization).replace('Bearer token-', '');
    if (req.method === 'POST' && req.url.startsWith('/v1/messages')) sent.push(token);
    const quota = Object.entries(stated(token)).map(([k, v]) => [`anthropic-ratelimit-unified-${k}`, String(v)]);
    res.writeHead(200, { 'content-type': 'text/event-stream', ...Object.fromEntries(quota) }).end(REPLY);
  };
  const w = await engineWorld(t, { answer, own, config: { accounts, warmupSeconds: 2 } });
  // What it says about keep-warm is there a moment after the port.
  const warm = async () => JSON.parse((await ask(w.port, { path: '/teamclaude/status', key: POOL_KEY, method: 'GET' })).text).warm;
  const row = async id => (await warm())?.accounts.find(a => a.id === id) ?? {};
  return { sent, row };
}
