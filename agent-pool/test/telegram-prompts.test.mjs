// Requests of agents in Telegram when an answer and /clear come at the same time: one message of each stays open.
import assert from 'node:assert/strict';
import { test } from 'node:test';
import { createPrompts } from '../src/server/approvals.mjs';

const sleep = ms => new Promise(r => setTimeout(r, ms));
const question = (text, options, multiSelect) => ({ question: text, options: options.map(label => ({ label })), multiSelect });
const TWO = [question('Delete?', ['Yes', 'No']), question('Where?', ['Here', 'There'])];

/** A window whose messages take a moment to arrive and to change. */
function open(delay = 30) {
  const w = { shown: new Map(), said: [], last: 0, failing: 0 };
  const ui = {
    say: text => { w.said.push(text); },
    file: async () => {},
    async ask(text, buttons) {
      if (w.failing && !--w.failing) throw Object.assign(new Error('Too Many Requests'), { code: 429 });
      const id = ++w.last;
      w.shown.set(id, { text, buttons });
      await sleep(delay);
      return id;
    },
    async edit(id, text, buttons) {
      await sleep(delay);
      if (w.shown.has(id)) w.shown.set(id, { text, buttons });
    },
  };
  const prompts = createPrompts(ui);
  return {
    ...w, w, prompts,
    ask(input, tool = 'AskUserQuestion') {
      const asked = { answer: null };
      prompts.ask({ session: 's', tool, input, label: 'Shop' }).then(x => { asked.answer = x?.hookSpecificOutput.decision; });
      return asked;
    },
    live: () => [...w.shown].filter(([, m]) => m.buttons.length).map(([id, m]) => ({ id, ...m })),
    tap: (id, row) => prompts.press(w.shown.get(id).buttons[row][0].callback_data),
    async clear() {
      const top = w.last;
      await prompts.askAgain(top);
      for (let id = 1; id <= top; id++) w.shown.delete(id);
    },
  };
}

test('an answer just before /clear: only the next question is open', async () => {
  const f = open(), asked = f.ask({ questions: TWO });
  await sleep(50);
  f.tap(1, 0);
  await f.clear();
  await sleep(150);
  assert.deepEqual(f.live().map(m => /Where\?/.test(m.text)), [true]);
  f.tap(f.live()[0].id, 1);
  await sleep(50);
  assert.deepEqual(asked.answer.updatedInput.answers, { 'Delete?': 'Yes', 'Where?': 'There' });
});

test('an answer while /clear asks again: a reply to the answered question changes nothing, and says so', async () => {
  const f = open(), asked = f.ask({ questions: TWO });
  await sleep(50);
  const run = f.clear();
  await sleep(5);
  f.tap(1, 0);
  await run;
  await sleep(150);
  assert.deepEqual(f.live().map(m => /Where\?/.test(m.text)), [true]);
  const answered = [...f.shown].find(([, m]) => /Delete\?/.test(m.text));
  assert.match(answered[1].text, /Answered: Yes/);
  assert.equal(f.prompts.reply(answered[0], 'No, do not delete'), true, 'it does not go to the agent either');
  assert.match(f.said.join(), /answered already/);
  assert.equal(asked.answer, null);
  f.prompts.reply(f.live()[0].id, 'Elsewhere');
  await sleep(50);
  assert.deepEqual(asked.answer.updatedInput.answers, { 'Delete?': 'Yes', 'Where?': 'Elsewhere' });
});

test('what is typed before the next question is shown is not taken for its answer', async () => {
  const f = open(), asked = f.ask({ questions: TWO });
  await sleep(50);
  f.prompts.typed('s', 'Yes');
  assert.equal(f.prompts.typed('s', 'really'), true);
  assert.match(f.said.join(), /not used/);
  await sleep(100);
  f.prompts.typed('s', 'Here');
  await sleep(50);
  assert.deepEqual(asked.answer.updatedInput.answers, { 'Delete?': 'Yes', 'Where?': 'Here' });
});

test('a tick while the question is sent again shows in the new message', async () => {
  const f = open(), asked = f.ask({ questions: [question('Colors?', ['Red', 'Blue'], true)] });
  await sleep(50);
  const run = f.clear();
  await sleep(5);
  f.tap(1, 0);
  await run;
  await sleep(60);
  assert.equal(f.live().length, 1);
  assert.equal(f.live()[0].buttons[0][0].text, '[x] Red');
  f.tap(f.live()[0].id, 2);
  await sleep(50);
  assert.deepEqual(asked.answer.updatedInput.answers, { 'Colors?': 'Red' });
});

test('it cannot be asked again: that is told, and both copies close with one answer', async () => {
  const f = open(), command = f.ask({ command: 'ls' }, 'Bash');
  await sleep(50);
  f.ask({ plan: 'A step of the plan.\n'.repeat(300) }, 'ExitPlanMode');
  await sleep(50);
  f.w.failing = 2;                  // the second message from now
  await assert.rejects(f.prompts.askAgain(f.w.last), /Too Many/);
  assert.equal(f.live().length, 3);
  f.tap(1, 0);
  await sleep(60);
  assert.equal(command.answer.behavior, 'allow');
  assert.equal(f.live().length, 1, 'only the plan still waits');
});

test('ids of a bot that was disconnected are not deleted in the window of the next one', async () => {
  const f = open();
  f.ask({ command: 'ls' }, 'Bash');
  await sleep(50);
  await f.prompts.askAgain(f.w.last);      // the first message is to be deleted, which did not happen
  f.prompts.closeAll();
  assert.deepEqual(await f.prompts.askAgain(0), []);
});
