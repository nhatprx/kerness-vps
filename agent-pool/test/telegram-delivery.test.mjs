// A message from Telegram on its way to an agent and back, in the whole app with a fake Claude Code.
import assert from 'node:assert/strict';
import { after, test } from 'node:test';
import { app } from './support/telegram-app.mjs';
import { fakeTelegram, sleep, stopAll, until } from './support/telegram-rig.mjs';

after(stopAll);
async function setUp(options) {
  const tg = await fakeTelegram();
  return { tg, ...await app(tg, options) };
}

test('messages close together never run two programs in one chat', async () => {
  const { tg, runs } = await setUp({ slow: true });
  tg.say(undefined, null, { media_group_id: 'g', caption: 'album SLOW', photo: [{ file_id: 'x', file_size: 10 }] });
  await sleep(900);
  tg.say('one SLOW');
  tg.say('two');
  tg.say('three');
  const words = ['album', 'one', 'two', 'three'];
  await until('all answered', () => words.every(w => runs().some(r => r.end?.includes(w))), 15_000, () => JSON.stringify(runs()));
  let open = 0;
  for (const r of runs()) {
    open += r.start ? 1 : -1;
    assert.ok(open < 2, JSON.stringify(runs()));
  }
  const all = runs().filter(r => r.start).map(r => r.start).join('\n');
  assert.ok(all.indexOf('one') < all.indexOf('two') && all.indexOf('two') < all.indexOf('three'), all);
});

test('words of a run in the background are not taken for what is typed later', async () => {
  const { tg, talk } = await setUp();
  tg.say('continue');
  await tg.wait(/ANSWER to continue/);
  assert.equal(tg.all(/You, on the computer/).length, 0);
  await sleep(500);
  talk.user('continue', 'claude-vscode');
  await tg.wait(/You, on the computer[^]*continue/);
});

test('a stopped turn ends the wait for an answer', async () => {
  const { tg, talk, ask, editor, mute, runs } = await setUp();
  await editor();
  await mute();
  tg.say('HANG here');
  const working = await tg.wait(/Working on it/);
  // The stand-in drops an interrupt that reaches it before the turn has begun, and HANG would then never end.
  // The notice is no proof that it has: measured here the turn begins 41 ms before the notice is seen, and a
  // loaded machine loses that order. Its own record of the turn is proof.
  await until('the turn began', () => runs().some(r => r.got === 'HANG here'));
  tg.press(tg.button(working, /Stop/));
  await sleep(1500);
  assert.equal(await Promise.race([ask('for the computer'), sleep(1500)]), '');
  talk.user('typed later', 'claude-vscode');
  talk.answer('not for Telegram', 'claude-vscode');
  await sleep(4000);
  assert.equal(tg.all(/not for Telegram/).length, 0);
});

test('a turn without an answer ends the wait too', async () => {
  const { tg, talk, editor, mute } = await setUp();
  await editor();
  await mute();
  tg.say('SILENT');
  await tg.wait(/Working on it/);
  await sleep(3500);
  talk.answer('not for Telegram', 'claude-vscode');
  await sleep(4000);
  assert.equal(tg.all(/not for Telegram/).length, 0);
});

test('an answer from just before the message does not end the wait', async () => {
  const { tg, talk, ask, editor, mute } = await setUp();
  await editor();
  await mute();
  talk.answer('the one before', 'claude-vscode', -100);
  tg.say('HANG on');
  await tg.wait(/Working on it/);
  await sleep(1500);
  ask('its question').catch(() => {});       // still open when the test ends
  await tg.wait(/its question/, 3000);
  assert.equal(tg.all(/the one before/).length, 0);
});

test('a message to a chat that was just closed is refused, and leaves no trace', async () => {
  const { tg, talk, editor, mute } = await setUp();
  const { child } = await editor();
  child.stdin.end();
  await sleep(100);
  tg.say('too late');
  await tg.wait(/Not sent: /);
  assert.equal(tg.all(/Working on it/).length, 0);
  await sleep(500);
  talk.user('too late', 'claude-vscode');
  await tg.wait(/You, on the computer[^]*too late/);
  await mute();
  talk.answer('not for Telegram', 'claude-vscode');
  await sleep(4000);
  assert.equal(tg.all(/not for Telegram/).length, 0);
});

test('messages that waited together are shown once, and as whose they are', async () => {
  const { tg, editor } = await setUp({ from: 'claude-vscode' });
  const { type } = await editor();
  // LONG keeps the first turn open for five seconds (fake-claude.mjs). What follows has to be queued while it
  // runs to come back in one answer, and one second of SLOW was too narrow a window for a loaded machine.
  type('first LONG');
  await tg.wait(/You, on the computer[^]*first LONG/);
  type('typed here');
  tg.say('sent there');
  type('typed again');
  await tg.wait(/ANSWER to (?=[^]*typed here)(?=[^]*sent there)(?=[^]*typed again)/);
  await sleep(1000);
  assert.equal(tg.all(/^<b>You[^]*typed here/).length, 1);
  assert.equal(tg.all(/^<b>You[^]*typed again/).length, 1);
  assert.equal(tg.all(/^<b>You[^]*sent there/).length, 0);
});

test('plain messages that became one line are shown once each', async () => {
  const { tg, editor } = await setUp({ from: 'claude-vscode' });
  const { type } = await editor();
  // LONG keeps the first turn open for five seconds (fake-claude.mjs). What follows has to be queued while it
  // runs to come back in one answer, and one second of SLOW was too narrow a window for a loaded machine.
  type('first LONG');
  await tg.wait(/You, on the computer[^]*first LONG/);
  type('red');
  type('blue');
  await tg.wait(/ANSWER to red\nblue/);
  await sleep(1000);
  assert.equal(tg.all(/^<b>You[^]*red/).length, 1);
  assert.equal(tg.all(/^<b>You[^]*blue/).length, 1);
});
