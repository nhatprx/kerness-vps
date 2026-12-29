// The placeholder token of an editor on a computer that is signed out of Claude: when it is written, and when never.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { entry, ENV_KEY, POOL, variables } from './support/editor-home.mjs';
import { signingInEditor, STATUS } from './support/signing-in-editor.mjs';

const TOKEN = entry('ANTHROPIC_AUTH_TOKEN', 'agent-pool');
const withVariables = list => JSON.stringify({ [ENV_KEY]: list });
const skip = process.platform === 'win32' ? 'the made-up Claude Code is a shell script' : false;
const signInOf = async ({ ide, id }) => (await ide.list()).ides.find(i => i.id === id).signIn;

test('signed out: the placeholder is added once and taken away again', { skip }, async () => {
  const before = '{\n  "a": 1\n}\n', world = signingInEditor(before, STATUS.out);
  const { log } = await world.ide.connect('vscode');
  assert.deepEqual(variables(world.read()), [POOL, TOKEN]);
  assert.match(log.join('\n'), /a placeholder token lets the chat open/);
  const once = world.read();
  await world.ide.connect('vscode');
  assert.equal(world.read(), once);
  await world.ide.disconnect('vscode');
  assert.equal(world.read(), before);
});

test('signed in: nothing is added, and a placeholder from before goes', { skip }, async () => {
  const world = signingInEditor('{}', STATUS.in);
  const { log } = await world.ide.connect('vscode');
  assert.deepEqual(variables(world.read()), [POOL]);
  assert.doesNotMatch(log.join('\n'), /placeholder/);
  const later = signingInEditor(withVariables([POOL, TOKEN]), STATUS.in);
  assert.match((await later.ide.connect('vscode')).log.join('\n'), /removed the placeholder token/);
  assert.deepEqual(variables(later.read()), [POOL]);
});

test('a credential of the user\'s own stays, connected and after', { skip }, async () => {
  for (const name of ['ANTHROPIC_AUTH_TOKEN', 'ANTHROPIC_API_KEY', 'CLAUDE_CODE_OAUTH_TOKEN']) {
    const mine = entry(name, 'made-up'), world = signingInEditor(withVariables([mine]), STATUS.out);
    await world.ide.connect('vscode');
    assert.deepEqual(variables(world.read()), [mine, POOL], name);
    await world.ide.disconnect('vscode');
    assert.deepEqual(variables(world.read()), [mine], name);
  }
});

test('without a clear answer the file keeps what it had', { skip }, async () => {
  for (const script of ['echo what', 'exit 1', `echo '{"loggedIn":"no"}'`, 'echo null']) {
    for (const list of [[POOL], [TOKEN, POOL]]) {
      const world = signingInEditor(withVariables(list), script);
      assert.equal((await world.ide.connect('vscode')).ok, true);
      assert.deepEqual(variables(world.read()), list, script);
      assert.equal(await signInOf(world), null);
    }
  }
});

test('a program that hangs is given up on', { skip, timeout: 30_000 }, async () => {
  const world = signingInEditor('{}', 'exec sleep 60');
  await world.ide.connect('vscode');
  assert.deepEqual(variables(world.read()), [POOL]);
});

test('a Claude Code from before `auth status` is never started', { skip }, async () => {
  for (const version of ['2.1.40', '2.0.99', '1.9.50']) {
    const world = signingInEditor('{}', STATUS.out, version);
    await world.ide.connect('vscode');
    assert.deepEqual([world.asked(), variables(world.read())], [null, [POOL]], version);
  }
  const newer = signingInEditor('{}', STATUS.out, '3.0.0');
  await newer.ide.connect('vscode');
  assert.deepEqual(variables(newer.read()), [POOL, TOKEN]);
});

test('it is asked with the editor\'s variables, not with the credentials of the app', { skip }, async t => {
  process.env.ANTHROPIC_API_KEY = 'made-up-of-the-app';
  t.after(() => { delete process.env.ANTHROPIC_API_KEY; });
  const world = signingInEditor(withVariables([entry('CLAUDE_CONFIG_DIR', '/made/up'), TOKEN]), STATUS.out);
  await world.ide.connect('vscode');
  const asked = world.asked();
  assert.equal(asked[0], 'auth status');
  assert(asked.includes('CLAUDE_CONFIG_DIR=/made/up'));
  assert.deepEqual(asked.filter(line => /^ANTHROPIC_(API_KEY|AUTH_TOKEN)=/.test(line)), []);
});

test('the list says what a connected editor needs', { skip }, async () => {
  const world = signingInEditor('{}', STATUS.in);
  await world.ide.connect('vscode');
  assert.equal(await signInOf(world), 'ok');
  world.becomes(STATUS.out);
  assert.equal(await signInOf(world), 'missing');
  await world.ide.connect('vscode');
  assert.equal(await signInOf(world), 'placeholder');
  world.becomes(STATUS.in);
  assert.equal(await signInOf(world), 'unneeded');
  await world.ide.connect('vscode');
  assert.equal(await signInOf(world), 'ok');
  await world.ide.disconnect('vscode');
  assert.equal(await signInOf(world), null);
});
