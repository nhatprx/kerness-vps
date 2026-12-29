// Between the app and Claude Code: the program in the editor (route-wrapper.mjs), what decides where a message goes
// (deliver.mjs), and a run in the background (runner.mjs).
import assert from 'node:assert/strict';
import { chmodSync, existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { connect, createServer } from 'node:net';
import { delimiter, join } from 'node:path';
import { after, test } from 'node:test';
import { atEnd, folder, fromApp, ROOT, SESSION, sleep, start, stopAll, until } from './support/telegram-rig.mjs';

const skip = process.platform === 'win32' && 'the wrapper is not used on Windows';
// Echoes what it reads. {"many":n} makes it write n long lines; it goes on for a while after its input has ended.
const ECHO = `let rest = '';
process.stdin.setEncoding('utf8').on('data', d => {
  const lines = (rest + d).split('\\n');
  rest = lines.pop();
  for (const l of lines) {
    for (let k = 0; k < (JSON.parse(l).many || 0); k++) process.stdout.write(JSON.stringify({ k, pad: 'p'.repeat(3000) }) + '\\n');
    process.stdout.write(l + '\\n');
  }
}).on('end', () => setTimeout(() => process.exit(0), 1500));`;

after(stopAll);

async function wrapped(more = {}) {
  const dir = folder(), sock = join(dir, 'r.sock'), echo = join(dir, 'echo.mjs');
  writeFileSync(echo, ECHO);
  const { createRoutes } = await fromApp('routes.mjs');
  const routes = createRoutes({ sock, before: async () => {}, moved() {}, ...more });
  await routes.listen();
  atEnd(() => routes.close());
  const wrapper = join(ROOT, 'src', 'server', 'route-wrapper.mjs');
  const child = start(process.execPath, [wrapper, sock, process.execPath, echo, '--resume', SESSION]);
  const c = { child, routes, out: '', err: '' };
  child.stdout.on('data', d => { c.out += d; });
  child.stderr.on('data', d => { c.err += d; });
  child.stdin.write('{"type":"first"}\n');
  await until('it runs', () => c.out.includes('first') && routes.has(SESSION));
  return c;
}

test('a message is refused once Claude Code\'s input is closed', { skip }, async () => {
  const { child, routes, out } = await wrapped();
  child.stdin.end();
  await sleep(200);
  await assert.rejects(routes.send(SESSION, { text: 'lost?' }), /just closed in the editor/);
  assert.ok(!out.includes('lost?'));
});

test('a message that waits for the editor to finish a line is refused when it closes instead', { skip }, async () => {
  const { child, routes } = await wrapped();
  child.stdin.write('{"type":"half');
  await sleep(200);
  const sent = assert.rejects(routes.send(SESSION, { text: 'lost?' }), /just closed in the editor/);
  await sleep(200);
  child.stdin.end();
  await sent;
});

test('a message that still waits is taken back, one that was handed over is not', { skip }, async () => {
  const c = await wrapped();
  assert.deepEqual(await c.routes.send(SESSION, { text: 'before' }), { busy: false, turns: true });
  c.child.stdin.write('{"type":"half');
  await sleep(200);
  const sent = assert.rejects(c.routes.send(SESSION, { text: 'taken back' }), /not wanted/);
  await sleep(200);
  c.routes.withdraw('not wanted');
  await sent;
  c.child.stdin.write('"}\n');
  await c.routes.send(SESSION, { text: 'after' });
  await until('all of it', () => c.out.includes('after'));
  assert.ok(c.out.includes('before') && !c.out.includes('taken back'));
});

test('taking back what is not there does not stop a later message', { skip }, async () => {
  const sock = join(folder(), 'r.sock'), echo = join(folder(), 'echo.mjs'), said = [];
  writeFileSync(echo, ECHO);
  const server = createServer(s => {
    s.setEncoding('utf8').on('data', d => { said.push(d); });
    s.write('{"go":1}\n{"drop":1}\n{"send":1,"content":[]}\n');
  });
  await new Promise(ok => server.listen(sock, ok));
  atEnd(() => server.close());
  const child = start(process.execPath, [
    join(ROOT, 'src', 'server', 'route-wrapper.mjs'), sock, process.execPath, echo, '--resume', SESSION,
  ]);
  child.stdin.write('{"type":"first"}\n');
  await until('the answer', () => said.join('').includes('"ack":1'), 5000);
});

test('a message is never known by the name of one before a restart of the app', { skip }, async () => {
  const { createRoutes } = await fromApp('routes.mjs');
  async function nameOfFirst() {
    const sock = join(folder(), 'r.sock'), routes = createRoutes({ sock, before: async () => {}, moved() {} });
    await routes.listen();
    atEnd(() => routes.close());
    const editor = connect(sock);
    atEnd(() => editor.destroy());
    editor.write(`{"hello":1,"session":"${SESSION}"}\n`);
    await until('the link', () => routes.has(SESSION));
    routes.send(SESSION, { text: 'x' }).catch(() => {});      // not answered before the test ends
    return JSON.parse(await new Promise(ok => { editor.setEncoding('utf8').once('data', ok); })).send;
  }
  assert.notEqual(await nameOfFirst(), await nameOfFirst());
});

test('one listener waits for room, however many lines there are', { skip }, async () => {
  const c = await wrapped();
  c.child.stdout.pause();
  c.child.stdin.write('{"many":2000}\n');
  await sleep(1000);
  c.child.stdout.resume();
  await until('all lines', () => c.out.includes('"many"'));
  assert.equal(c.out.trim().split('\n').length, 2002);
  assert.equal(c.err, '');
});

/** No editor will ask: after a start the app gives one 15 seconds to, which is longer than these tests wait. */
const notInEditor = deliver => { deliver.routes.found = async () => {}; };

test('nothing is passed on while writing to agents is off', { skip }, async () => {
  const { createDeliver } = await fromApp('deliver.mjs');
  const options = { control: false }, asked = [];
  let free;
  const gate = new Promise(r => { free = r; });
  const deliver = createDeliver({
    dataDir: folder(), wrapTaken: () => [], telegram: { options },
    chats: { source: () => ({ kind: 'claude', cwd: '/', oneOff: true }) },
    proxyPort: () => { asked.push(1); return gate.then(() => null); },
  });
  notInEditor(deliver);
  const chat = { id: SESSION }, msg = { text: 'x', images: [] };
  await assert.rejects(deliver.sendToAgent(chat, msg, true), /is off/);
  assert.equal(asked.length, 0);
  options.control = true;
  const first = assert.rejects(deliver.sendToAgent(chat, msg), /proxy is off/);
  const second = assert.rejects(deliver.sendToAgent(chat, msg), /writing to agents is off/);
  await sleep(20);
  deliver.stop();            // off and on again: what waited is not sent
  free();
  await Promise.all([first, second]);
  assert.equal(asked.length, 1);
});

/** Runs `check` with a program of our own as `claude`. */
async function withClaude(script, check) {
  const dir = folder(), bin = join(dir, 'bin'), work = join(dir, 'work'), path = process.env.PATH;
  for (const d of [bin, work]) mkdirSync(d);
  writeFileSync(join(bin, 'claude'), script(work));
  chmodSync(join(bin, 'claude'), 0o755);
  process.env.PATH = `${bin}${delimiter}${path}`;
  try {
    await check(work);
  } finally {
    process.env.PATH = path;
  }
}

/** deliver.mjs with a real program for `claude`, and what it needs of the app; `over` replaces some of that. */
async function delivering(work, over = {}) {
  const { createDeliver } = await fromApp('deliver.mjs'), { createSent } = await fromApp('telegram-sent.mjs');
  const none = () => null, sent = createSent(), ended = [];
  const telegram = {
    options: { control: true }, linked: true, notice: none, sending: sent.sending, modelOf: none, effortOf: none, modeOf: none,
    runOver: sent.runOver,
    runEnded(id, at) {
      sent.runEnded(id, at);
      ended.push(id);
    },
  };
  const chats = { source: () => ({ kind: 'claude', cwd: work, oneOff: true }), scan: async () => {}, ...over.chats };
  const deliver = createDeliver({
    dataDir: folder(), chats, telegram, wrapTaken: () => [], proxyPort: over.proxyPort || (async () => 1),
  });
  notInEditor(deliver);
  return { deliver, sent, over: ended, chat: { id: SESSION } };
}
// It is asked for its version before a run, which is not one.
const RUNS = () => '#!/bin/sh\n[ "$1" = --version ] && exit\necho x >> runs\nsleep 0.3\n';
const runsIn = work => existsSync(join(work, 'runs')) ? readFileSync(join(work, 'runs'), 'utf8').length / 2 : 0;
/** Something that waits until it is let go. */
function gate() {
  const held = [];
  return { held, wait: () => new Promise(done => { held.push(done); }), open: value => held.splice(0).forEach(f => f(value)) };
}

test('messages that wait can be dropped before their run is looked for', { skip }, () => withClaude(RUNS, async work => {
  const look = gate(), { deliver, over, chat } = await delivering(work, { chats: { scan: look.wait } });
  await deliver.sendToAgent(chat, { text: 'one' });
  await deliver.sendToAgent(chat, { text: 'two' });
  await until('the run is over', () => look.held.length);
  assert.equal(await deliver.takeBack(SESSION), 1);
  assert.equal(await deliver.takeBack(SESSION), 0);
  look.open();
  await until('the second look', () => look.held.length);
  look.open();
  await until('told that it is over', () => over.length);
  await sleep(300);
  assert.equal(runsIn(work), 1);
}));

test('they can still be dropped while the app looks where the chat is open', { skip }, () => withClaude(RUNS, async work => {
  const ports = gate(), { deliver, chat } = await delivering(work, { proxyPort: ports.wait });
  const first = deliver.sendToAgent(chat, { text: 'one' });
  await until('looking', () => ports.held.length);
  ports.open(1);
  await first;
  await deliver.sendToAgent(chat, { text: 'two' });
  await deliver.sendToAgent(chat, { text: 'three' });
  await until('looking for the next run', () => ports.held.length);
  assert.equal(deliver.runner.busy(SESSION), false);
  assert.equal(await deliver.takeBack(SESSION), 2);
  ports.open(1);
  await sleep(400);
  assert.equal(runsIn(work), 1);
  const fresh = deliver.sendToAgent(chat, { text: 'just sent' });
  await until('looking again', () => ports.held.length);
  assert.equal(await deliver.takeBack(SESSION), 1);
  ports.open(1);
  await fresh;
  const last = deliver.sendToAgent(chat, { text: 'after the stop' });
  await until('and again', () => ports.held.length);
  ports.open(1);
  await last;
  await until('it runs', () => runsIn(work) === 2);
}));

test('a run that cannot start leaves nothing at work, but what was sent before stays', { skip }, async () => {
  const { deliver, sent, chat } = await delivering(join(folder(), 'gone'));
  await withClaude(RUNS, () => assert.rejects(deliver.sendToAgent(chat, { text: 'x' }), /folder of that chat is gone/));
  assert.equal(sent.atWork.has(SESSION), false);
  assert.equal(sent.since(SESSION), null);
  sent.sending(SESSION, null);
  await withClaude(RUNS, () => assert.rejects(deliver.sendToAgent(chat, { text: 'x' }), /folder of that chat is gone/));
  assert.equal(sent.atWork.has(SESSION), true);
});

test('a second start that fails is reported, and does not end the app', { skip }, () => withClaude(
  work => `#!/bin/sh\nrmdir '${work}'\necho 'This session was started with another account' >&2\nexit 1\n`, async work => {
    const { createRunner } = await fromApp('runner.mjs');
    const runner = createRunner({ settings: () => '{}' });
    const how = await new Promise(onEnd => runner.run({ session: SESSION, cwd: work, text: 'x', onEnd }));
    assert.match(how.error, /folder of that chat is gone/);
    assert.ok(!existsSync(work) && !runner.busy(SESSION));
  }));

test('what is being written is told as it comes, and not what a helper of the agent writes', { skip }, async () => {
  const told = [], c = await wrapped({ words: (...x) => told.push(x) });
  const event = (e, parent = null) => c.child.stdin.write(`${JSON.stringify({ type: 'stream_event', event: e, parent_tool_use_id: parent })}\n`);
  const text = words => ({ type: 'content_block_delta', index: 0, delta: { type: 'text_delta', text: words } });
  event({ type: 'content_block_start', index: 0, content_block: { type: 'text', text: '' } });
  event(text('Xin '));
  event(text('chào'));
  event(text('HELPER'), 'toolu_1');
  event({ type: 'content_block_delta', index: 1, delta: { type: 'input_json_delta', partial_json: '"text_delta"' } });
  await until('the words', () => told.length);
  event(text(', bạn'));
  await until('the rest', () => told.length === 2);
  assert.deepEqual(told, [[SESSION, 'Xin chào', true], [SESSION, ', bạn', false]]);
  assert.equal(c.out.match(/stream_event/g).length, 6, 'the editor gets all of it');
});

test('without the file that finds the app Claude Code starts all the same', { skip }, async () => {
  const dir = folder(), alone = join(dir, 'route-wrapper.mjs'), echo = join(dir, 'echo.mjs');
  writeFileSync(alone, readFileSync(join(ROOT, 'src', 'server', 'route-wrapper.mjs')));
  writeFileSync(echo, ECHO);
  const child = start(process.execPath, [alone, join(dir, 'r.sock'), process.execPath, echo, '--resume', SESSION]);
  let out = '';
  child.stdout.on('data', d => { out += d; });
  child.stdin.write('{"type":"first"}\n');
  await until('it runs', () => out.includes('first'), 5000);
});
