// What becomes of messages from Telegram when something ends before they were read or answered: the app, a run in the
// background, the chat in the editor, or the right to write. In the whole app with a fake Claude Code.
import assert from 'node:assert/strict';
import { existsSync, mkdirSync, readFileSync, statSync, symlinkSync } from 'node:fs';
import { after, test } from 'node:test';
import { app } from './support/telegram-app.mjs';
import { AS_CLAUDE, calledClaude, fakeTelegram, SESSION, sleep, start, stopAll, until } from './support/telegram-rig.mjs';

const skip = process.platform === 'win32' && 'a link to Node stands in for Claude Code, and programs are ended with signals';
after(stopAll);
async function setUp(options) {
  const tg = await fakeTelegram();
  return { tg, ...await app(tg, options) };
}
const got = runs => runs().map(r => r.got || r.start).filter(Boolean);
/** Whether what the agent asks is left to the computer: it goes to Telegram only while an answer is waited for. */
const leftToComputer = async ask => await Promise.race([ask('a question'), sleep(2000).then(() => 'asked')]) === '';

test('quitting starts nothing that waits, and the next start says what was not sent', { skip }, async () => {
  const { tg, at, runs, restart } = await setUp();
  tg.say('HANG one');
  await until('it runs', () => runs().length);
  tg.say('secret two');
  await tg.wait(/still working/);
  tg.say('secret three');
  await until('both wait', () => tg.all(/still working/).length === 2);
  const file = at('data/telegram-unsent.json');
  await restart(() => {
    assert.equal(statSync(file).mode & 0o777, 0o600);
    const [entry, ...others] = JSON.parse(readFileSync(file, 'utf8'));
    assert.deepEqual([entry.id, entry.n, others.length], [SESSION, 2, 0]);
    assert.doesNotMatch(readFileSync(file, 'utf8'), /secret/);
  });
  await tg.wait(/Agent Pool was closed, so 2 messages that were waiting were not sent/, 15_000);
  await until('its file is gone', () => !existsSync(file));       // removed once the message is out
  assert.deepEqual(got(runs), ['HANG one']);
});

test('quitting takes back what waits for the editor to open', { skip }, async () => {
  const { tg, runs, editor, restart } = await setUp();
  tg.say('HANG one');
  await tg.wait(/Working on it/);
  const opened = editor();
  await sleep(1500);
  tg.say('for the editor');
  await sleep(1000);
  await restart();
  await opened;
  await tg.wait(/1 message that was waiting was not sent/, 15_000);
  await sleep(1000);
  assert.deepEqual(got(runs), ['HANG one']);
});

test('turning writing off takes back what waits for the editor to open', { skip }, async () => {
  const { tg, api, runs, editor } = await setUp();
  tg.say('HANG one');
  await tg.wait(/Working on it/);
  const opened = editor();
  await sleep(1500);
  tg.say('for the editor');
  await sleep(1000);
  await api('/api/telegram/options', { control: false });
  await opened;
  await tg.wait(/Not sent: writing to agents is off/);
  await sleep(1000);
  assert.deepEqual(got(runs), ['HANG one']);
});

test('turning writing off says how many messages were dropped', { skip }, async () => {
  const { tg, api } = await setUp();
  tg.say('HANG one');
  await tg.wait(/Working on it/);
  tg.say('two');
  await tg.wait(/still working/);
  await api('/api/telegram/options', { control: false });
  await tg.wait(/turned off, so 1 message that was waiting was not sent/);
});

test('the end of a run leaves the wait for a message that went into the editor', { skip }, async () => {
  const { tg, editor, mute } = await setUp();
  await mute();
  tg.say('LONG one');
  await tg.wait(/Working on it/);
  const opened = editor();
  await sleep(1500);
  tg.say('SLOW two');
  await opened;
  await tg.wait(/ANSWER to SLOW two/);
});

test('a tab that is opened and closed leaves the wait for a run', { skip }, async () => {
  const { tg, open, mute } = await setUp();
  await mute();
  tg.say('LONG one');
  await tg.wait(/Working on it/);
  const tab = open();
  await sleep(3000);
  tab.kill('SIGKILL');
  await tg.wait(/ANSWER to LONG one/);
});

test('a command ends the wait with its answer, though it is written down in other words', { skip }, async () => {
  const { tg, editor, ask, mute } = await setUp();
  await editor();
  await mute();
  tg.say('/review it');
  await tg.wait(/ANSWER to \/review it/);
  await sleep(3000);
  assert.ok(await leftToComputer(ask));
});

test('a chat that is closed before a message was read says so', { skip }, async () => {
  const { tg, editor } = await setUp();
  const { child } = await editor();
  tg.say('HANG one');
  await tg.wait(/Working on it/);
  await sleep(800);
  tg.say('never read');
  await tg.wait(/Sent\. The agent/);
  child.stdin.end();
  await tg.wait(/The chat was closed before the agent read this\. Send it again\./);
  await sleep(1000);
  assert.equal(tg.all(/closed before the agent read/).length, 1);
});

test('a chat that is closed after a message was read says nothing', { skip }, async () => {
  const { tg, editor } = await setUp();
  const { child } = await editor();
  tg.say('HANG one');
  await tg.wait(/Working on it/);
  child.stdin.end();
  await sleep(4000);
  assert.equal(tg.all(/closed before the agent read/).length, 0);
});

test('a terminal is not closed when its agent went to work after the question', { skip }, async () => {
  const { tg, at, talk } = await setUp({ from: 'cli' });
  mkdirSync(at('terminal'));
  symlinkSync(process.execPath, at('terminal/claude'));
  const terminal = start(at('terminal/claude'), [...AS_CLAUDE, '-e', 'setInterval(() => {}, 1000)'], { stdio: 'ignore' });
  await calledClaude(terminal);
  const { port, secret } = JSON.parse(readFileSync(at('data/telegram-hook.json'), 'utf8'));
  await fetch(`http://127.0.0.1:${port}/hooks/agent-pool-open`, {
    method: 'POST', headers: { authorization: `Bearer ${secret}`, 'x-pid': String(terminal.pid) },
    body: JSON.stringify({ session_id: SESSION }),
  });
  tg.say('from the phone');
  const question = await tg.wait(/Close it there and send/);
  talk.user('a long job', 'cli');
  tg.press(tg.button(question, /Close it/));
  await tg.wait(/Not sent: the agent is at work in this chat on the computer/);
  assert.equal(terminal.signalCode, null);
});
