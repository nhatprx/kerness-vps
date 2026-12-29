// The parts that the Telegram options need, each of which can fail by itself: the editors and the door are stand-ins.
import { after, before, test } from 'node:test';
import assert from 'node:assert/strict';
import { mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { throwawayFolder } from './support/cleanup.mjs';
import { until } from './support/wait.mjs';

const dir = throwawayFolder(), settings = join(dir, 'claude', 'settings.json');
let createTelegramHook;
before(async () => {
  // Read when the modules load, or in this process only: no settings of the person who runs this are touched.
  Object.assign(process.env, { AP_DATA_DIR: join(dir, 'data'), CLAUDE_CONFIG_DIR: join(dir, 'claude'), AP_HOOK_RETRY_MS: '50' });
  delete process.env.DEMO;
  for (const name of ['data', 'claude']) mkdirSync(join(dir, name));
  ({ createTelegramHook } = await import('../src/server/telegram-hook.mjs'));
});
const made = [];
after(() => made.forEach(hook => hook.close()));

/** `doors`: what each try to open the door does, null for well. `wraps` collects what the editors were given. */
function world({ settings: text = '{}', doors = [] } = {}) {
  writeFileSync(settings, text);
  const wraps = [], options = { prompts: true, control: true };
  const open = async () => {
    const why = doors.shift();
    if (why) throw new Error(why);
  };
  const hook = createTelegramHook({
    telegram: { options, prompts: { closeAll() {} } }, helper: { settle() {} }, onAsk: async () => null,
    ide: { wrap: async program => { wraps.push(program); return []; } },
    deliver: { sock: join(dir, 'data', 'door'), routes: { listen: open, close() {} }, openChats: { report() {} } },
  });
  made.push(hook);
  return { hook, wraps, options };
}

test('without the hooks the editors are set up, and only the hooks are tried again', async () => {
  const { hook, wraps } = world({ settings: 'not json' });
  await assert.rejects(hook.sync(), /not valid JSON/);
  assert.equal(wraps.length, 1);
  assert.ok(wraps[0], 'the editors are pointed at the program');
  assert.match(hook.setupProblem(), /not valid JSON/);
  assert.equal(hook.reachesEditors(), true);
  writeFileSync(settings, '{}');
  await until('the hooks', () => hook.setupProblem() === null);
  assert.match(readFileSync(settings, 'utf8'), /PermissionRequest/);
  assert.equal(wraps.length, 1, 'the editors were left alone meanwhile');
});

test('a door that does not open: no message is promised until it does, and both reasons are said', async () => {
  const { hook } = world({ settings: 'not json', doors: ['the door is stuck.', 'the door is stuck.'] });
  await assert.rejects(hook.sync(), /not valid JSON.* the door is stuck\.$/s);
  assert.equal(hook.reachesEditors(), false);
  writeFileSync(settings, '{}');
  await until('all of it', () => hook.setupProblem() === null);
  assert.equal(hook.reachesEditors(), true);
});

test('turned off, everything is taken out again', async () => {
  const { hook, wraps, options } = world();
  await hook.sync();
  Object.assign(options, { prompts: false, control: false });
  await hook.sync();
  assert.equal(wraps.at(-1), null);
  assert.doesNotMatch(readFileSync(settings, 'utf8'), /agent-pool/);
  assert.deepEqual([hook.setupProblem(), hook.editorProblem()], [null, null]);
});
