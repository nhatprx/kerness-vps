// A run in the background on a computer that is signed out of Claude: it starts with the placeholder token there, and
// never where a sign-in or a credential of the user's own is known.
import assert from 'node:assert/strict';
import { chmodSync, existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { delimiter, join } from 'node:path';
import { after, test } from 'node:test';
import { putStandIn } from './support/stand-in.mjs';
import { folder, fromApp, SESSION, stopAll, until } from './support/telegram-rig.mjs';

const { settleRun } = await fromApp('editor-sign-in.mjs');
const { createBackgroundRuns } = await fromApp('background-runs.mjs');
const TOKEN = 'ANTHROPIC_AUTH_TOKEN', PLACEHOLDER = 'agent-pool';
const CREDENTIALS = [TOKEN, 'ANTHROPIC_API_KEY', 'CLAUDE_CODE_OAUTH_TOKEN'];
const bare = Object.fromEntries(Object.entries(process.env).filter(([name]) => !/^(ANTHROPIC|CLAUDE)/.test(name)));
after(stopAll);

/** What `auth status` answers. As with the real one, a credential in its environment counts as signed in. */
const STATUS = {
  in: 'console.log(JSON.stringify({ loggedIn: true }))',
  out: `const has = ${JSON.stringify(CREDENTIALS)}.some(name => process.env[name]);
    console.log(JSON.stringify({ loggedIn: has })); process.exitCode = has ? 0 : 1`,
  unknown: 'console.log("what")',
  hangs: 'setInterval(() => {}, 1000)',
};

// Node stands in for Claude Code, also on Windows: it has a version of its own, and runs `auth` of the folder it is in.
function folderWith(status) {
  const cwd = folder();
  writeFileSync(join(cwd, 'auth'), `require('node:fs').writeFileSync('asked', JSON.stringify(process.env));\n${STATUS[status]};\n`);
  return { cwd, asked: () => JSON.parse(readFileSync(join(cwd, 'asked'), 'utf8')) };
}
const settled = (status, more = {}) => settleRun(process.execPath, { env: { ...bare, ...more }, cwd: folderWith(status).cwd });

test('signed out: the run gets the placeholder, and nothing else changes', async () => {
  assert.deepEqual(await settled('out', { MADE_UP: 'x' }), { ...bare, MADE_UP: 'x', [TOKEN]: PLACEHOLDER });
  assert.deepEqual(await settled('out', { [TOKEN]: '' }), { ...bare, [TOKEN]: PLACEHOLDER });
});

test('signed in: the run gets no placeholder, also not the one the app was started with', async () => {
  assert.deepEqual(await settled('in'), bare);
  assert.deepEqual(await settled('in', { [TOKEN]: PLACEHOLDER }), bare);
});

test('a credential the app was started with stays', async () => {
  for (const name of CREDENTIALS) assert.deepEqual(await settled('out', { [name]: 'made-up' }), { ...bare, [name]: 'made-up' }, name);
});

test('without a clear answer nothing changes', async () => {
  for (const more of [{}, { [TOKEN]: PLACEHOLDER }]) assert.deepEqual(await settled('unknown', more), { ...bare, ...more });
  const gone = join(folder(), 'gone');
  assert.deepEqual(await settleRun(gone, { env: bare, cwd: folder() }), bare);
  assert.deepEqual(await settleRun(process.execPath, { env: bare, cwd: gone }), bare);
});

test('it is asked in the folder of the run, and the placeholder does not count', async () => {
  const { cwd, asked } = folderWith('out');
  await settleRun(process.execPath, { env: { ...bare, [TOKEN]: PLACEHOLDER, CLAUDE_CONFIG_DIR: '/made/up' }, cwd });
  assert.equal(asked()[TOKEN], undefined);
  assert.equal(asked().CLAUDE_CONFIG_DIR, '/made/up');
});

// From here on the program is started as `claude`, with the arguments of a run, which Node itself refuses.

/** Answers as the real one does (2.1.358): only with a sign-in, and else says what to do. Notes how it was started. */
const claude = (status, version) => `#!${process.execPath}
const args = process.argv.slice(2), told = require('node:path').join(__dirname, 'started');
require('node:fs').appendFileSync(told, JSON.stringify({ args, pid: process.pid, token: process.env.${TOKEN} ?? null }) + '\\n');
if (args[0] === '--version') console.log('${version} (Claude Code)');
else if (args[0] === 'auth') { ${STATUS[status]} }
else {
  const answers = ${status === 'in'} || process.env.${TOKEN};
  console.log(JSON.stringify({ type: 'result', is_error: !answers, result: answers ? 'made-up answer' : 'Not logged in' }));
  process.exitCode = answers ? 0 : 1;
}
`;

/** One message to a chat that is open nowhere. `during` is called once it was sent. */
async function sendTo(status, { version = '2.1.41', during } = {}) {
  const dir = folder(), at = name => join(dir, name), path = process.env.PATH;
  for (const d of ['bin', 'work', 'data']) mkdirSync(at(d));
  const windows = process.platform === 'win32', script = at(windows ? 'bin/claude.cjs' : 'bin/claude');
  writeFileSync(script, claude(status, version));
  chmodSync(script, 0o755);
  if (windows) putStandIn(at('bin/claude.exe'), script);
  const kept = CREDENTIALS.map(name => [name, process.env[name]]);
  for (const name of CREDENTIALS) delete process.env[name];
  process.env.PATH = `${at('bin')}${delimiter}${path}`;
  const none = () => null, telegram = { sending: () => none, modelOf: none, effortOf: none, modeOf: none, words: none };
  const lines = () => existsSync(at('bin/started')) ? readFileSync(at('bin/started'), 'utf8').trim().split('\n') : [];
  const started = () => lines().map(l => JSON.parse(l));
  const runs = createBackgroundRuns({ dataDir: at('data'), telegram });
  try {
    const how = await new Promise((onEnd, failed) => {
      runs.start({ id: SESSION }, { text: 'x' }, { cwd: at('work'), proxyPort: 1234, onEnd });
      Promise.resolve(during?.(runs.runner, started)).catch(failed);
    });
    return { how, started: started(), settings: readFileSync(at('data/telegram-run.json'), 'utf8'), busy: runs.runner.busy(SESSION) };
  } finally {
    process.env.PATH = path;
    for (const [name, value] of kept) if (value !== undefined) process.env[name] = value;
  }
}
const FINE = { cancelled: false, error: null };

test('signed out: the message is answered, and the token is in no argument and no file', async () => {
  const { how, started, settings } = await sendTo('out');
  assert.deepEqual(how, FINE);
  assert.deepEqual(started.map(s => s.token), [null, null, PLACEHOLDER]);
  assert.ok(started.every(s => !s.args.includes(PLACEHOLDER)));
  assert.deepEqual(JSON.parse(settings), { env: { ANTHROPIC_BASE_URL: 'http://localhost:1234' } });
});

test('signed in: the run uses that sign-in', async () => {
  const { how, started } = await sendTo('in');
  assert.deepEqual(how, FINE);
  assert.deepEqual(started.map(s => s.token), [null, null, null]);
});

test('unknown: the run starts as it is, and what Claude Code says about it is told', async () => {
  const { how, started } = await sendTo('unknown');
  assert.equal(how.error, 'Not logged in');
  assert.equal(started.at(-1).token, null);
});

test('a Claude Code from before `auth status` is only asked for its version', async () => {
  const { started } = await sendTo('out', { version: '2.1.40' });
  assert.deepEqual(started.map(s => s.args[0]), ['--version', '-p']);
});

test('stopped while it is being asked: the chat was at work, and no run starts', async () => {
  const { how, started, busy } = await sendTo('hangs', { during: async (runner, soFar) => {
    assert.ok(runner.busy(SESSION));
    await until('it is asked', () => soFar().length === 2);
    assert.ok(runner.cancel(SESSION));
  } });
  assert.deepEqual(how, { cancelled: true, error: null });
  assert.ok(!busy);
  assert.deepEqual(started.map(s => s.args[0]), ['--version', 'auth']);
  await until('nobody is asked any more', () => {
    try { return !process.kill(started[1].pid, 0); } catch { return true; }
  }, 3000);
});
