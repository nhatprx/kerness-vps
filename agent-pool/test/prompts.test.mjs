// What Telegram is asked and what Claude Code gets back, without Telegram or Claude Code.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createPrompts } from '../src/server/approvals.mjs';
import { sleep } from './support/wait.mjs';

function setup(t) {
  const out = [], files = [];
  const prompts = createPrompts({
    ask: async (text, buttons) => {
      out.push({ t: text, b: buttons });
      return out.length;
    },
    edit: async (id, text) => { out[id - 1].t = text; },
    say: text => out.push({ t: text }),
    file: async (name, text) => { files.push(text); },
  });
  t.after(() => prompts.closeAll());
  const ask = (tool, input) => prompts.ask({ session: 's', tool, input, label: 'L', chat: 'c' });
  const press = (message, row) => prompts.press(out[message].b.at(row)[0].callback_data);
  return { prompts, out, files, ask, press };
}
const sent = () => sleep(30);

test('a command is asked for in words, shown on request, and allowed', async t => {
  const { out, ask, press } = setup(t);
  const answer = ask('Bash', { command: 'git push && rm x', description: 'Send the work' });
  await sent();
  assert.match(out[0].t, /Asks to: Send the work\nIt uses git push, rm\./);
  assert.deepEqual(out[0].b.flat().map(b => b.text), ['Accept', 'Refuse', 'Details']);
  press(0, 1);
  await sent();
  assert.match(out[1].t, /git push && rm x/);
  press(0, 0);
  assert.equal((await answer).hookSpecificOutput.decision.behavior, 'allow');
});

test('details too long for a message come as a file, whole', async t => {
  const { files, ask, press } = setup(t);
  ask('Bash', { command: 'y'.repeat(9000) });
  await sent();
  press(0, 1);
  await sent();
  assert.equal(files[0].length, 9000);
});

test('a plan is shown without its code and accepted', async t => {
  const { out, ask, press } = setup(t);
  const answer = ask('ExitPlanMode', { plan: '## Plan\n1. do\n```js\na\nb\n```' });
  await sent();
  assert.match(out[0].t, /Do you accept this plan\?[^]*1\. do/);
  assert(!/a\nb/.test(out[0].t));
  assert.deepEqual(out[0].b.flat().map(b => b.text), ['Accept', 'Refuse']);
  press(0, 0);
  assert((await answer).hookSpecificOutput.decision.updatedInput.plan);
});

test('questions are asked one by one and answered by button or by typing', async t => {
  const { prompts, out, ask, press } = setup(t);
  const question = i => ({ question: `Q${i}`, multiSelect: i === 2, options: [{ label: 'A', description: 'use `x`' }, { label: 'B' }] });
  const answer = ask('AskUserQuestion', { questions: [1, 2, 3].map(question) });
  await sent();
  assert.match(out[0].t, /Question 1 of 3/);
  press(0, 0);
  await sent();
  assert.match(out[1].t, /Question 2 of 3/);
  press(1, 0);
  press(1, 1);
  press(1, -1);
  await sent();
  assert.match(out[2].t, /Question 3 of 3/);
  assert(prompts.typed('s', 'own words'));
  assert.deepEqual((await answer).hookSpecificOutput.decision.updatedInput.answers, { Q1: 'A', Q2: 'A, B', Q3: 'own words' });
  assert(!prompts.typed('s', 'x'));
});
