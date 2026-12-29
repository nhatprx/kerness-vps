// What the user presses and types in Telegram: requests of agents, and where a message goes.
import assert from 'node:assert/strict';
import { after, test } from 'node:test';
import { atEnd, fakeTelegram, fromApp, linkedTelegram, sleep, stopAll, TOKEN, until } from './support/telegram-rig.mjs';

const chatA = { id: 'A', agent: 'Claude', project: 'shop', title: 'first' };
async function linked(over, saved) {
  const tg = await fakeTelegram(), made = await linkedTelegram(tg, over, saved);
  atEnd(() => made.telegram.close());
  return { tg, ...made };
}
after(stopAll);
const rejected = [];
process.on('unhandledRejection', e => rejected.push(e.message));

test('a question that cannot be sent leaves the rest to the computer', async () => {
  const { tg, telegram } = await linked();
  const question = q => ({ question: q, options: [{ label: 'x' }, { label: 'y' }] });
  let answer;
  telegram.ask(chatA, { tool: 'AskUserQuestion', input: { questions: [question('one'), question('two')] } }).then(a => { answer = a; });
  const m = await tg.wait(/one/);
  tg.down = true;
  tg.press(tg.button(m, /x/));
  await until('the request is closed', () => answer === null);
  await sleep(100);
  assert.deepEqual(rejected, []);
  tg.down = false;
  await until('it says where to answer', () => /Answer on the computer\./.test(m.text));
});

test('buttons work while a message is being delivered', async () => {
  const { tg, telegram } = await linked({ sendToAgent: () => sleep(4000) });
  let answer;
  telegram.ask(chatA, { tool: 'Bash', input: { command: 'ls' } }).then(a => { answer = a; });
  const m = await tg.wait(/Asks to/);
  tg.say('hello');
  await sleep(300);
  tg.press(tg.button(m, /Accept/));
  await until('accepted', () => answer, 1500);
});

test('a reply to a message from before a restart asks which chat, and keeps the pick', async () => {
  const { tg, got } = await linked();
  tg.say('delete the old branch', 90);
  const m = await tg.wait(/Which chat is this for\?/);
  assert.deepEqual(got, []);
  tg.press(tg.button(m, /second/));
  await until('sent', () => got.length);
  tg.say('just typing');
  await until('sent too', () => got.length === 2);
  assert.deepEqual(got, [['B', 'delete the old branch'], ['A', 'just typing']]);
  assert.equal(tg.all(/Which chat/).length, 1);
});

test('a reply goes to the chat of its message, also to one of the user\'s own', async () => {
  const { tg, telegram, got } = await linked();
  telegram.notice({ ...chatA, id: 'B', title: 'second' }, 'about the second');
  const about = await tg.wait(/about the second/);
  const mine = tg.say('to the second', about.id);
  await until('sent', () => got.length);
  tg.say('and more', mine);
  await until('sent too', () => got.length === 2);
  assert.deepEqual(got, [['B', 'to the second'], ['B', 'and more']]);
});

test('what was held is not sent once writing to agents was turned off', async () => {
  const { tg, telegram, got } = await linked();
  telegram.offer(chatA, { text: 'held', images: [] }, { open: true });
  const data = tg.button(await tg.wait(/Close it there/), /Close it there/);
  await telegram.setOptions({ control: false });
  tg.press(data);
  await until('told', () => tg.notices().some(n => /is off/.test(n || '')));
  await telegram.setOptions({ control: true });
  tg.press(data);
  await until('told again', () => tg.notices().some(n => /no longer waiting/.test(n || '')));
  assert.deepEqual(got, []);
});

test('an answer ends the work of a muted chat too', async () => {
  const { tg, telegram } = await linked({}, { mute: ['A'] });
  telegram.said(chatA, { text: 'go', parts: ['go'], at: Date.now() });
  telegram.answer(chatA, { text: 'done', at: Date.now() });
  await telegram.setFollow({ id: 'A', on: true });
  await sleep(2500);
  assert.equal(tg.calls.filter(([method]) => method === 'sendChatAction').length, 0, 'not shown as typing');
  assert.equal(tg.all(/done/).length, 0);
});

test('what was held does not outlive the link', async () => {
  const { tg, telegram, got } = await linked();
  telegram.offer(chatA, { text: 'held', images: [] }, { open: true });
  const data = tg.button(await tg.wait(/Close it there/), /Close it there/);
  await telegram.disconnect();
  await telegram.connect(TOKEN);
  tg.say(`/start ${telegram.view().link.split('=')[1]}`);
  await tg.wait(/Linked/);
  await telegram.setOptions({ control: true });
  tg.press(data);
  await until('told', () => tg.notices().some(n => /no longer waiting/.test(n || '')));
  assert.deepEqual(got, []);
});

test('a command without a known risk points to Details', async () => {
  const { tg, telegram } = await linked();
  telegram.ask(chatA, { tool: 'Bash', input: { command: 'make all', description: 'Build it' } });
  assert.match((await tg.wait(/Build it/)).text, /Tap Details to see the exact command\./);
  telegram.ask(chatA, { tool: 'Bash', input: { command: 'rm x', description: 'Tidy up' } });
  const risky = await tg.wait(/Tidy up/);
  assert.match(risky.text, /It uses rm\./);
  assert.doesNotMatch(risky.text, /Tap Details/);
});

test('risks that hide in a command are named', async () => {
  const { risks } = await fromApp('words.mjs');
  const cases = {
    'find . -name "*.log" -delete': ['find -delete'],
    'git -C ../x -c user.name="A B" push origin main': ['git push'],
    'git --no-pager --git-dir /x/.git reset --hard': ['git reset'],
    'mv new.db data.db': ['mv'],
    'python3 -c "import shutil"': ['a python3 script'],
    'node --no-warnings -e "x()"': ['a node script'],
    'bash -lc "x"': ['a bash script'],
    'python3 - <<EOF\nx\nEOF': ['a python3 script'],
    'perl -pi -e s/a/b/ f': ['a perl script'],
    'cd x && rm -rf y; git  push && ls': ['rm', 'git push'],
    'ls form': [], 'git status': [], 'git -C x log': [], 'node build.mjs': [], 'python3 -m http.server': [], 'find . -name delete': [],
  };
  for (const [command, names] of Object.entries(cases)) assert.deepEqual(risks(command), names, command);
  const before = Date.now();
  risks(`git ${'-c '.repeat(20_000)}`);
  risks('find '.repeat(20_000));
  assert.ok(Date.now() - before < 2000, 'a hostile command does not hold up the app');
});
