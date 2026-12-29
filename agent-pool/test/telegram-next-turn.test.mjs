// A message sent while the agent is at work gets a turn of its own, which may begin the moment the one before is over.
// Until that turn has ended its answer and questions go to Telegram, also when the chat is muted or that is turned off.
import assert from 'node:assert/strict';
import { existsSync, readFileSync, writeFileSync } from 'node:fs';
import { after, test } from 'node:test';
import { app } from './support/telegram-app.mjs';
import { fakeTelegram, fromApp, SESSION, sleep, stopAll, until } from './support/telegram-rig.mjs';

after(stopAll);
async function setUp() {
  const tg = await fakeTelegram();
  return { tg, ...await app(tg) };
}

for (const [kind, text] of [['words', 'plain LONG'], ['a command', '/review LONG'], ['a path', '/Users/me/x.txt LONG']]) {
  test(`${kind} sent while it works: the next turn asks and answers in Telegram`, async () => {
    const { tg, editor, mute, ask, runs } = await setUp();
    await editor();
    await mute();
    // The first turn has to still be running when the second message gets into the editor, or nothing is sent
    // "while it works" and the app rightly says "Working on it." instead. LONG gives that turn five seconds
    // (fake-claude.mjs), where SLOW gave one: a loaded machine lost that second and the case failed there.
    tg.say('LONG one');
    await tg.wait(/Working on it/);
    // The notice comes from the wrapper's ack, which it answers before Claude Code has begun the turn. Measured
    // here, the turn begins 26-42 ms around the notice, and a loaded machine loses that order: the second message
    // is then acked while nothing is at work yet, whatever the turn lasts. Wait for the stand-in's own record.
    await until('the first turn began', () => runs().some(r => r.got === 'LONG one'));
    tg.say(text);
    await tg.wait(/Sent\. The agent is at work/);
    await tg.wait(/ANSWER to LONG one/);
    await sleep(3000);         // the end of the first turn was looked at
    assert.equal(tg.sent.filter(m => m.text.includes(`ANSWER to ${text}`)).length, 0);
    ask('a question').catch(() => {});       // still open when the test ends
    await tg.wait(/a question/, 1500);
    await until('its answer', () => tg.sent.some(m => m.text.includes(`ANSWER to ${text}`)));
    assert.equal(tg.all(/You, on the computer/).length, 0);
    await sleep(3000);
    assert.equal(await Promise.race([ask('one more'), sleep(1500)]), '', 'then the wait is over');
  });
}

// A tab keeps the program it was opened with. `hides` is what an older one did not say.
for (const [age, hides] of [['neither the beginning nor the end', ['begun', 'ended', 'turns']], ['only the end', ['begun', 'turns']]]) {
  test(`a tab whose program reports ${age} of turns: a command does not hold the wait`, async () => {
    const { tg, at, talk, editor, mute, ask, runs } = await setUp(), file = at('data/route-wrapper.mjs');
    const own = readFileSync(file, 'utf8'), start = 'const tell = o => {';
    assert.ok(own.includes(start));
    writeFileSync(file, own.replace(start, `${start} for (const k of ${JSON.stringify(hides)}) delete o[k];`));
    await editor();
    await mute();
    // The first turn has to still be running when the second message gets into the editor, or nothing is sent
    // "while it works" and the app rightly says "Working on it." instead. LONG gives that turn five seconds
    // (fake-claude.mjs), where SLOW gave one: a loaded machine lost that second and the case failed there.
    tg.say('LONG one');
    await tg.wait(/Working on it/);
    // The notice comes from the wrapper's ack, which it answers before Claude Code has begun the turn. Measured
    // here, the turn begins 26-42 ms around the notice, and a loaded machine loses that order: the second message
    // is then acked while nothing is at work yet, whatever the turn lasts. Wait for the stand-in's own record.
    await until('the first turn began', () => runs().some(r => r.got === 'LONG one'));
    tg.say('/review SLOW');
    await tg.wait(/Sent\. The agent is at work/);
    await sleep(8000);         // both turns are over: five seconds of the first and one of the second
    talk.user('typed later', 'claude-vscode');
    talk.answer('for the computer', 'claude-vscode');
    await sleep(4000);
    assert.equal(tg.all(/for the computer/).length, 0);
    assert.equal(await Promise.race([ask('a question'), sleep(1500)]), '');
  });
}

test('each command that waits has a turn of its own, after the words sent before it', async () => {
  const { createSent } = await fromApp('telegram-sent.mjs');
  const sent = createSent(), now = Date.now(), waits = () => sent.since(SESSION) != null;
  const send = text => {
    sent.sending(SESSION, { text });
    sent.queued(SESSION);
  };
  ['words', '/one', '/two'].forEach(send);
  sent.turnOver(SESSION, now + 10_000, true);            // the turn they waited for
  sent.foreign(SESSION, ['words'], now + 10_001);
  sent.turnEnded(SESSION, now + 20_000);                 // the answer to the words
  sent.turnOver(SESSION, now + 20_001, true);
  sent.turnEnded(SESSION, now + 30_000);                 // the end of /one
  sent.turnOver(SESSION, now + 30_001, true);
  assert.ok(waits());
  sent.turnEnded(SESSION, now + 40_000);
  assert.ok(!waits());
});

test('what was not sent is told again until Telegram took it', async () => {
  const { tg, at, runs, restart } = await setUp(), file = at('data/telegram-unsent.json');
  tg.say('HANG one');
  await until('it runs', () => runs().length);
  tg.say('two');
  await tg.wait(/still working/);
  await restart(() => { tg.down = true; });
  await sleep(3000);
  assert.equal(JSON.parse(readFileSync(file, 'utf8'))[0].n, 1);
  await restart(() => { tg.down = false; });
  await tg.wait(/1 message that was waiting was not sent/, 15_000);
  await until('the note is gone', () => !existsSync(file));
  assert.equal(tg.all(/was not sent/).length, 1);
});
