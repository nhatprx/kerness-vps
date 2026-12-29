// Everything a scenario with the real Claude Code needs: fake API, fake Telegram, Agent Pool with the bot
// linked and sending every chat, and a made-up project to work in. All of it is gone after the test.
import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { isolatedEnv, startApp } from './app-server.mjs';
import { stopAll, throwawayFolder } from './cleanup.mjs';
import { claudeChats } from './claude-chats.mjs';
import { putOnPath } from './claude-program.mjs';
import { openEditor } from './editor.mjs';
import { fakeApi } from './fake-api.mjs';
import { fakeTelegram, TOKEN } from './fake-telegram.mjs';
import { openTerminal } from './terminal.mjs';
import { until } from './wait.mjs';

/** The user's own settings of Claude Code: what Agent Pool adds must leave them as they were. */
export const USER_SETTINGS = '{\n  "theme": "dark",\n  "hooks": {"PermissionRequest": [{"matcher":"Zzz",'
  + '"hooks":[{"type":"command","command":"true"}]}]}\n}\n';
export const DEVICE_KEY = 'apd-inference-key-1';

function places() {
  const dir = throwawayFolder(), env = isolatedEnv(dir), work = join(dir, 'shop'), config = env.CLAUDE_CONFIG_DIR;
  for (const folder of [work, config]) mkdirSync(folder, { recursive: true });
  Object.assign(env, { ANTHROPIC_AUTH_TOKEN: 'dummy', CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC: '1' });
  putOnPath(dir, env);
  writeFileSync(join(config, 'settings.json'), USER_SETTINGS);
  const trust = { hasCompletedOnboarding: true, theme: 'dark', projects: { [work]: { hasTrustDialogAccepted: true } } };
  writeFileSync(join(config, '.claude.json'), JSON.stringify(trust));
  return { dir, env, work, config, data: join(dir, 'data') };
}

const poolConfig = upstream => ({
  proxy: { apiKey: 'tc-test-key-123456', clientKeys: [{ name: 'laptop', key: DEVICE_KEY, scope: 'inference' }] },
  upstream,
  accounts: [{ id: 'a', name: 'A', type: 'oauth', accessToken: 'ta', refreshToken: 'r', expiresAt: Date.now() + 9e8, upstream }],
});

// Remote access with a stand-in for cloudflared, which only says where the gateway listens.
function fakeTunnel(data) {
  const remote = join(data, 'remote');
  mkdirSync(remote, { recursive: true });
  writeFileSync(join(remote, 'tunnel.json'), '{}');
  writeFileSync(join(remote, 'remote.json'), JSON.stringify({ enabled: true, hostname: 'x.example.com', tunnelId: 't', tunnelName: 'n' }));
  writeFileSync(join(remote, 'cloudflared'),
    `#!/bin/sh\nwhile [ "$1" != "--url" ]; do shift; done\necho "$2" > "${data}/gateway"\nexec sleep 300\n`, { mode: 0o755 });
}

function chatActions(world) {
  const { tg, api } = world;
  return {
    say: tg.say, press: tg.press, find: tg.find, all: tg.all,
    next: () => tg.nextMessage,
    message: id => tg.messages.get(id),
    until: (what, check, ms) => until(what, check, ms ?? 30_000, () => tg.all().map(m => `${m.id} ${m.text}`).join('\n')),
    button: (message, pattern) => message.reply_markup.inline_keyboard.flat().find(b => pattern.test(b.text)).callback_data,
    key: session => createHash('sha256').update(session).digest('hex').slice(0, 12),
    /** The session of the chat that sent a prompt matching `pattern`. */
    session: pattern => {
      const found = api.log.filter(line => pattern.test(line)).map(line => JSON.parse(line).session).find(Boolean);
      assert(found, `no session for ${pattern}`);
      return found;
    },
    settings: () => JSON.parse(readFileSync(join(world.config, 'settings.json'), 'utf8')),
  };
}

async function link(world) {
  await world.app.startProxy();
  const state = await world.app.api('/api/telegram/connect', { token: TOKEN });
  world.say(`/start ${state.link.split('=')[1]}`);
  await world.until('linked', () => world.find(/Linked/));
  await world.app.api('/api/telegram/follow', { all: true });
}

export async function agentWorld(t, { control = true, tunnel = false } = {}) {
  const open = [];
  t.after(async () => {
    for (const close of open.reverse()) await close();
    await stopAll();
  });
  const world = places();
  world.api = await fakeApi();
  world.tg = await fakeTelegram();
  open.push(world.api.close, world.tg.close);
  if (tunnel) fakeTunnel(world.data);
  world.app = await startApp({ data: world.data, env: world.env, config: poolConfig(world.api.url), telegram: world.tg.url });
  open.push(world.app.close);
  world.proxyUrl = world.app.proxyUrl;
  Object.assign(world, chatActions(world), claudeChats(world));
  world.editor = options => openEditor(world, options);
  world.terminal = (...args) => openTerminal(world, ...args);
  await link(world);
  if (!control) await world.app.api('/api/telegram/options', { control: false });
  return world;
}

const EMOJI = /[\u2300-\u23ff\u25a0-\u27bf\u{1f000}-\u{1faff}]/u;

/** What holds for every message the bot ever sent. */
export function checkEveryMessage(world) {
  const bare = world.all().filter(m => !m.reply_markup && !/^Working: /.test(m.text)).map(m => m.text.slice(0, 160));
  assert.deepEqual(bare, [], 'every message has buttons');
  assert(!world.all().some(m => EMOJI.test(m.text + JSON.stringify(m.reply_markup || ''))), 'no emoji');
  assert(!world.all().some(m => /· App/.test(m.text)));
}

/** The editor only ever gets answers to what it asked itself: nothing of Agent Pool's reaches it. */
export function checkNothingOfOursReaches(editor) {
  const asked = editor.lines.filter(l => l.type === 'control_request').map(l => l.request_id);
  const foreign = editor.lines.filter(l => l.type === 'control_response'
    && l.response.request_id !== 'init' && !asked.includes(l.response.request_id));
  assert.deepEqual(foreign, [], 'nothing of ours reaches the editor');
}

/** An editor chat that has said something, and is the one picked in Telegram. */
export async function pickedEditorChat(world) {
  const n = world.next(), editor = world.editor();
  editor.type('ide chat');
  const answer = await world.until('IDE answers', () => world.find(/IDE[^]*ANSWER/, n));
  const session = editor.session();
  world.press(world.button(answer, /Write to this chat/), answer.id);
  await world.until('picked the IDE chat', () => world.find(/You are in/, n));
  return { editor, session };
}
