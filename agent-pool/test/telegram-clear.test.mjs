// /clear in Telegram: what goes, what stays, and what is asked again.
import assert from 'node:assert/strict';
import { test } from 'node:test';
import {
  add, CHAT, DAY, agent, clear, deletions, fake, fill, find, openChat, refuse, restart, seconds, shown,
  sleep, tap, tg, toAgent, until, write,
} from './support/telegram-window.mjs';

test('it is in the menu, and needs neither an open chat nor the right to write', async () => {
  const menu = await until('the menu', () => fake.calls.find(c => c.method === 'setMyCommands'));
  assert.match(menu.b.commands.find(c => c.command === 'clear').description, /only this window/);
  const note = await clear();
  assert.deepEqual(shown(), [note], 'only the note is left');
  assert.match(note.text, /was emptied\. Your chats with agents go on/);
  assert(note.markup.keyboard, 'the buttons under the text field come with it');
  assert.deepEqual(toAgent, []);
});

test('over 100 messages, some from before a restart; the chat stays picked and the agent hears nothing', async () => {
  await tg.setOptions({ control: true });
  await openChat();
  fill(340);
  await restart();
  const note = await clear();
  assert.deepEqual(shown(), [note]);
  assert(deletions().length >= 4);
  assert.match(JSON.stringify(note.markup), /Exit chat.*To: shop/);
  write('still there?');
  await until('the message to the agent', () => toAgent.length);
  assert.deepEqual(toAgent, ['still there?']);
});

test('nothing to delete, and twice in a row', async () => {
  await clear();
  const first = find(/was emptied/).id;
  write('/clear'); write('/clear');
  const note = await until('a new note', () => shown().find(m => m.id > first && /was emptied/.test(m.text)));
  await sleep(300);
  assert.deepEqual(shown(), [note], 'one note for both');
});

test('messages over two days old stay, and the note says so', async () => {
  fake.messages.clear();
  fill(250, { date: seconds() - 3 * DAY });
  const border = fake.last;
  fill(130);
  const note = await clear(/^This window was/);
  assert.match(note.text, /over two days old\. Remove them in Telegram itself/);
  assert.equal(shown().filter(m => m.id > border).length, 1, 'all that is newer is gone');
  assert.equal(shown().filter(m => m.id <= border).length, 250);
  assert(deletions().length < 40, `the border is found quickly: ${deletions().length} calls`);
});

test('a single message that is refused does not end the walk', async () => {
  fill(50);
  const odd = add('a dice', { date: seconds() - 3 * DAY });
  fill(50);
  await clear();
  assert.deepEqual(shown().filter(m => !/^This window/.test(m.text)).map(m => m.id), [odd]);
});

test('429: waits as long as told, while answers and commands go on', async () => {
  let refused = 0, at = 0;
  fake.trouble = m => {
    if (m !== 'deleteMessages' || refused) return null;
    refused = 1; at = Date.now();
    return refuse(429, 'Too Many Requests: retry after 2', { retry_after: 2 });
  };
  write('/clear');
  await until('the refusal', () => refused);
  tg.alert('An alert meanwhile'); write('/help');
  await until('both', () => find(/An alert meanwhile/) && find(/^Use the buttons/));
  assert(Date.now() - at < 1500, 'neither waited');
  assert.equal(deletions().length, 1);
  await until('the note', () => find(/was emptied/));
  assert(Date.now() - at >= 1900);
  assert(find(/An alert meanwhile/), 'what came after /clear stays');
});

test('429 for longer than is sensible: gives up and says when to try again', async () => {
  fake.trouble = m => m === 'deleteMessages' ? refuse(429, 'Too Many Requests: retry after 600', { retry_after: 600 }) : null;
  const note = await clear(/was not emptied/);       // nothing was deleted yet
  assert.match(note.text, /again in 10 min/);
  assert.equal(deletions().length, 1);
  fake.trouble = () => null;
  await clear(/was emptied/);
});

test('Telegram out of reach: a few tries, nothing lost, and it can be sent again', async () => {
  const asked = tg.ask(CHAT, { tool: 'Bash', input: { command: 'ls', description: 'List files' } });
  const id = (await until('the request', () => find(/List files/))).id;
  const sends = () => fake.calls.filter(c => c.method === 'sendMessage' && /List files/.test(c.b.text)).length;
  fake.trouble = m => /deleteMessages|sendMessage/.test(m) ? 'down' : null;
  write('/clear');
  await until('three more tries', () => sends() === 4);
  fake.trouble = () => null;
  const note = await until('the note', () => find(/not emptied\. Could not reach Telegram\. Send \/clear again/));
  assert(!/was emptied/.test(note.text));
  assert.equal(deletions().length, 0);
  tap(id, find(/List files/).markup.inline_keyboard[0][0].callback_data);
  assert.equal((await asked).hookSpecificOutput.decision.behavior, 'allow');
});

test('out of reach while deleting: a few tries, then it says that not all is gone', async () => {
  fill(150);
  fake.trouble = m => m === 'deleteMessages' && deletions().length ? 'down' : null;
  const note = await clear(/not fully emptied/);
  assert.match(note.text, /Could not reach Telegram/);
  assert.equal(deletions().length, 4);
});

test('a long plan that cannot be asked again keeps all its messages', async () => {
  tg.ask(CHAT, { tool: 'ExitPlanMode', input: { plan: 'A step of the plan.\n'.repeat(400) } });
  await until('the plan', () => find(/plan above/) && shown().filter(m => /A step/.test(m.text)).length === 3);
  const before = shown().map(m => m.id);
  fake.trouble = (m, b) => m === 'sendMessage' && /plan above/.test(b.text)
    ? refuse(429, 'Too Many Requests: retry after 600', { retry_after: 600 }) : null;
  const note = await clear(/^This window was not emptied/);
  assert.match(note.text, /again in 10 min/);
  assert.equal(deletions().length, 0);
  assert(before.every(id => fake.messages.has(id)));
  fake.trouble = () => null;
  await clear(/was emptied/);
  assert.equal(shown().filter(m => /A step/.test(m.text)).length, 3);
  assert.equal(shown().filter(m => /plan above/.test(m.text)).length, 1);
});

test('a request, a long plan and a half answered question are asked again below', async () => {
  const command = tg.ask(CHAT, { tool: 'Bash', input: { command: 'ls', description: 'List files' } });
  const plan = tg.ask(CHAT, { tool: 'ExitPlanMode', input: { plan: 'A step of the plan.\n'.repeat(200) } });
  const options = ['Red', 'Blue'].map(label => ({ label }));
  const questions = [{ question: 'Which colors?', options, multiSelect: true }];
  const question = tg.ask(CHAT, { tool: 'AskUserQuestion', input: { questions } });
  const button = (pattern, row) => {
    const m = find(pattern);
    return [m.id, m.markup.inline_keyboard[row][0].callback_data];
  };
  await until('all three', () => find(/List files/) && find(/plan above/) && find(/Which colors/) && find(/A step of the plan/));
  tap(...button(/Which colors/, 1));
  await until('the tick', () => /\[x\] Blue/.test(JSON.stringify(find(/Which colors/).markup)));
  const top = fake.last;
  await clear();
  await until('the plan', () => find(/A step of the plan/));
  assert(shown().every(m => m.id > top));
  assert.equal(shown().filter(m => /List files/.test(m.text)).length, 1);
  assert.match(JSON.stringify(find(/Which colors/).markup), /\[x\] Blue/, 'what was ticked stays ticked');
  tap(...button(/Which colors/, 2)); tap(...button(/plan above/, 0));
  write('No, use find', { reply_to_message: { message_id: find(/List files/).id } });
  assert.deepEqual((await question).hookSpecificOutput.decision.updatedInput.answers, { 'Which colors?': 'Blue' });
  assert.equal((await plan).hookSpecificOutput.decision.behavior, 'allow');
  assert.match((await command).hookSpecificOutput.decision.message, /No, use find/);
});

test('a message of the user that waits for a chat is asked about again', async () => {
  await tg.setOptions({ control: true });
  write('Please fix it');
  await until('the question', () => find(/^Which chat/));
  await clear();
  const again = await until('the question again', () => find(/^Which chat/));
  tap(again.id, again.markup.inline_keyboard[0][0].callback_data);
  await until('the message to the agent', () => toAgent.length);
  assert.deepEqual(toAgent, ['Please fix it']);
});

test('one that was asked about below /clear is not asked about twice', async () => {
  await tg.setOptions({ control: true });
  let refused = false;
  fake.trouble = m => {
    if (m !== 'deleteMessages' || refused) return null;
    refused = true;
    return refuse(429, 'Too Many Requests: retry after 1', { retry_after: 1 });
  };
  write('/clear');
  await until('the refusal', () => refused);
  write('Please fix it');
  await until('the question', () => find(/^Which chat/));
  await until('the note', () => find(/was emptied/));
  await sleep(200);
  assert.equal(shown().filter(m => /^Which chat/.test(m.text)).length, 1);
});

test('a command is the whole word: longer ones are the agent\'s', async () => {
  await tg.setOptions({ control: true });
  await openChat();
  const theirs = ['clear', 'model', 'mode', 'exit', 'stop', 'on', 'off', 'ultracode', 'effort', 'chats', 'last', 'steps', 'start', 'help']
    .map(c => `/${c}-something now`);
  theirs.forEach(c => write(c));
  await until('all of them', () => toAgent.length === theirs.length);
  assert.deepEqual(toAgent, theirs);
  assert.equal(deletions().length, 0);
  write('/clear@pool_bot');
  await until('the note', () => find(/was emptied/));
  assert.equal(toAgent.length, theirs.length);
});

test('a running Working message starts anew, and one that is deleted by hand too', async () => {
  const step = text => tg.step(CHAT, { at: Date.now(), text });
  step('Read a file');
  const first = (await until('the steps', () => find(/^Working/))).id;
  await clear();
  const second = await until('new steps', () => find(/^Working/));
  assert(second.id > first);
  assert.match(second.text, /Read a file/);
  fake.messages.delete(second.id);
  step('Run a command');
  const third = await until('steps once more', () => find(/^Working/), 15_000);
  assert.match(third.text, /Run a command/);
  assert.equal(shown().filter(m => /^Working/.test(m.text)).length, 1);
});

test('a stranger and a stale command do nothing', async () => {
  const before = shown().length;
  write('/clear', {}, 666);
  write('/clear', { date: seconds() - 600 });
  write('/help');
  await until('the help', () => find(/^Use the buttons/));
  await sleep(200);
  assert.equal(deletions().length, 0);
  assert.equal(shown().length, before + 3);
});
