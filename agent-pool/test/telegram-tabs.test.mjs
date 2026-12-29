// Chats that are open in the editor when Telegram is linked, and what a linked bot may do from the start.
import { after, before, test } from 'node:test';
import assert from 'node:assert/strict';
import { existsSync, mkdirSync, readdirSync, readFileSync, rmSync, symlinkSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { app } from './support/telegram-app.mjs';
import { AS_CLAUDE, calledClaude, fakeTelegram, folder, fromApp, ROOT, SESSION, sleep, start, stopAll, until } from './support/telegram-rig.mjs';

const WIN = { skip: process.platform === 'win32' && 'a link to Node stands in for Claude Code' };
let tg, a;
before(async () => {
  tg = await fakeTelegram();
  a = await app(tg, { from: 'claude-vscode' });
});
after(stopAll);
/** A chat open in a process that messages cannot get into, listed as Claude Code lists it. */
async function oldTab(entrypoint = 'claude-vscode') {
  const named = a.at('claude-code'), fake = fileURLToPath(new URL('support/fake-claude.mjs', import.meta.url));
  if (!existsSync(named)) symlinkSync(process.execPath, named);      // the name of a process on macOS
  const child = start(named, [...AS_CLAUDE, fake, '--input-format', 'stream-json'], { stdio: ['pipe', 'ignore', 'inherit'], env: {
    ...process.env, FAKE_LOG: a.at('tab.log'), FAKE_TRANSCRIPT: a.at('tab.jsonl') } });
  await calledClaude(child);
  const file = a.at(`claude/sessions/${child.pid}.json`);
  mkdirSync(a.at('claude/sessions'), { recursive: true });
  writeFileSync(file, JSON.stringify({ pid: child.pid, sessionId: SESSION, status: 'idle', entrypoint }));
  function close() {
    child.kill('SIGKILL');
    rmSync(file);
  }
  return { child, close };
}
/** Closes the chat in the editor, and gives the app a moment to see it. */
async function closed(child) {
  child.stdin.end();
  await until('the editor to close', () => child.exitCode !== null || child.signalCode !== null);
  await sleep(2000);         // on a busy computer it takes that long
}

test('a linked bot answers prompts and writes to agents without being asked, and its hooks are in place', async () => {
  const { prompts, control } = await a.api('/api/telegram');
  assert.deepEqual([prompts, control], [true, true]);
  assert.match(readFileSync(a.at('claude/settings.json'), 'utf8'), /PermissionRequest/);
});

test('a chat that was open before: the message is kept, nothing is asked, and it goes in once the chat is opened again', WIN, async () => {
  const tab = await oldTab();
  const from = tg.sent.length, at = pattern => tg.sent.slice(from).findIndex(m => pattern.test(m.text));
  tg.say('first');
  await tg.wait(/Kept for a moment\./);
  await tg.wait(/could not be opened again by itself\. .*message is kept\. .*Reload Window/s);
  assert(at(/Kept for a moment/) < at(/Reload Window/), 'first that it is kept, then what to do by hand');
  await sleep(2500);
  assert.equal(a.runs().length, 0, 'nothing ran beside the open chat');
  assert.equal(tab.child.exitCode ?? tab.child.signalCode, null, 'and it was not ended');
  tab.close();
  const { child } = await a.editor();
  await until('the message', () => a.runs().some(r => r.got === 'first'), 20_000);
  assert.equal(tg.all(/close it there|Close it there|cannot tell whether/).length, 0);
  assert.equal(a.runs().filter(r => r.got === 'first' || r.start === 'first').length, 1, 'once');
  await closed(child);
});

test('a message sent after one that is kept does not overtake it, opened again or closed', WIN, async () => {
  const got = () => a.runs().map(r => r.got || r.start).filter(Boolean).join('|');
  const tab = await oldTab(), from = tg.sent.length;
  tg.say('one');
  await until('it is kept', () => tg.sent.slice(from).some(m => /Kept for a moment/.test(m.text)));
  tab.close();
  tg.say('two');
  await until('it is kept too', () => tg.sent.slice(from).some(m => /Kept too/.test(m.text)));
  assert.doesNotMatch(got(), /one|two/, 'nothing runs while the window may be loading again');
  const { child } = await a.editor();
  tg.say('three');
  await until('all of them', () => /one[\s\S]*two[\s\S]*three/.test(got()), 20_000);
  assert.equal(got().match(/one|two|three/g).join(), 'one,two,three');
  await closed(child);
});

test('a chat of the editor that is open in a terminal now is not taken for one in the editor', WIN, async () => {
  const from = tg.sent.length;
  const tab = await oldTab('cli');
  tg.say('in a terminal');
  await until('the question', () => tg.sent.slice(from).some(m => /open on the computer/.test(m.text)));
  assert(!tg.sent.slice(from).some(m => /Kept for a moment|Reload Window/.test(m.text)));
  tab.close();
});

test('settings that cannot be changed: it is said, and tried again by itself', async () => {
  const bot = await fakeTelegram();
  process.env.AP_HOOK_RETRY_MS = '500';
  const b = await app(bot, { settings: 'not json' });
  delete process.env.AP_HOOK_RETRY_MS;
  assert.match(bot.all(/^Linked/)[0].text, /do not work yet: .*not valid JSON/s);
  assert.match((await b.api('/api/telegram')).setupProblem, /not valid JSON/);
  writeFileSync(b.at('claude/settings.json'), '{}');
  await until('the hooks', () => /PermissionRequest/.test(readFileSync(b.at('claude/settings.json'), 'utf8')));
  await until('nothing wrong', async () => (await b.api('/api/telegram')).setupProblem === null);
  const [copy] = readdirSync(b.at('data/claude-backups'));
  assert.equal(readFileSync(b.at(`data/claude-backups/${copy}`), 'utf8'), '{}', 'the try that failed did not cost the copy');
});

test('without a report, the list of Claude Code tells that a chat is open nowhere', WIN, async () => {
  const dir = a.at('look');
  mkdirSync(`${dir}/sessions`, { recursive: true });
  const { createOpenChats } = await fromApp('open-chats.mjs'), { unlisted } = await fromApp('open-sessions.mjs');
  const known = process.env.CLAUDE_CONFIG_DIR;
  process.env.CLAUDE_CONFIG_DIR = dir;
  try {
    const chats = createOpenChats({ dataDir: dir }), others = await unlisted([]);
    for (const pid of others) writeFileSync(`${dir}/sessions/${pid}.json`, JSON.stringify({ pid, sessionId: 'another' }));
    assert.equal(await chats.state(SESSION), 'closed');
    rmSync(`${dir}/sessions`, { recursive: true });
    assert.equal(await chats.state(SESSION), 'unknown', 'a version without the list');
  } finally {
    if (known === undefined) delete process.env.CLAUDE_CONFIG_DIR;
    else process.env.CLAUDE_CONFIG_DIR = known;
  }
});
