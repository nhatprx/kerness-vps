// "Start 5-hour windows early": the real proxy starts Claude Code once for each account whose window is not running.
// A window starts with a request that carries the account's own token, so that is what is looked at.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { existsSync, readdirSync, readFileSync, symlinkSync } from 'node:fs';
import { join } from 'node:path';
import { CLAUDE, needsClaude } from './support/claude-program.mjs';
import { claude, homeWith, inSeconds, standIn, started, WIN } from './support/early-world.mjs';
import { until } from './support/wait.mjs';

const some = () => [claude('one'), claude('two'), claude('off', { disabled: true }), claude('codex', { provider: 'codex' })];
/** Waits until those accounts were sent their message, and then for two more looks. It goes on asking, as the app does:
 *  the proxy forgets a window that has ended when it is asked. */
async function settled({ row }, names, ms = 5000) {
  for (const name of names) await until(name, async () => (await row(`id-${name}`)).status === 'ok', 30_000);
  for (const end = Date.now() + ms; Date.now() < end;) {
    await row(`id-${names[0]}`);
    await new Promise(done => { setTimeout(done, 200); });
  }
}
async function bothOnce(world) {
  await settled(world, ['one', 'two']);
  assert.deepEqual(world.sent.sort(), ['one', 'two'], 'each with its own token, and only once');
  assert.deepEqual([(await world.row('id-off')).status, (await world.row('id-codex')).status], ['never', 'not-applicable']);
}

test('each idle account gets one message of its own, by the Claude Code of the extension', { skip: WIN }, async t => {
  const { home, own } = standIn();
  await bothOnce(await started(t, own, some()));
  const lines = readFileSync(join(home, 'args'), 'utf8').trim().split('\n').map(l => JSON.parse(l));
  for (const args of lines) assert(args.includes('--setting-sources=') && args.includes('--no-session-persistence'), args.join(' '));
});

test('the real Claude Code does that whatever the settings of the user say, and leaves no chat', { skip: needsClaude() }, async t => {
  const { home, own } = homeWith(file => symlinkSync(CLAUDE, file));
  await bothOnce(await started(t, own, some()));
  const chats = join(home, '.claude', 'projects');
  const left = existsSync(chats) ? readdirSync(chats, { recursive: true }).filter(f => f.endsWith('.jsonl')) : [];
  assert.deepEqual(left, []);
});

test('without a Claude Code on this computer it says why', { skip: WIN }, async t => {
  const { own } = homeWith(() => {}), { sent, row } = await started(t, own, some());
  await until('the reason', async () => (await row('id-one')).status === 'error', 30_000);
  assert.match((await row('id-one')).error, /ENOENT/);
  assert.deepEqual(sent, []);
});

test('an account that does not say when its window ends gets no second message', { skip: WIN }, async t => {
  const world = await started(t, standIn().own, [claude('one')], () => ({}));
  await settled(world, ['one']);
  assert.deepEqual(world.sent, ['one']);
  assert(Date.parse((await world.row('id-one')).restsUntil) > Date.now() + 4 * 3_600_000);
});

test('once a window has ended the next one is started, but not with the weekly quota used up', { skip: WIN }, async t => {
  const weekly = { one: 0.2, spent: 0.99 };
  const world = await started(t, standIn().own, [claude('one'), claude('spent')], name => (
    { '5h-utilization': 0.01, '5h-reset': inSeconds(4), '7d-utilization': weekly[name], '7d-reset': inSeconds(86_400) }));
  await settled(world, ['one', 'spent'], 9000);
  assert(world.sent.filter(name => name === 'one').length > 1, 'again after its window');
  assert.equal(world.sent.filter(name => name === 'spent').length, 1);
  assert.deepEqual([(await world.row('id-one')).weekSpent, (await world.row('id-spent')).weekSpent], [false, true]);
});

test('accounts that share a person or a name each get their own', { skip: WIN }, async t => {
  const person = { accountUuid: 'uuid-shared' };
  const accounts = [claude('codex', { name: 'same', provider: 'codex' }), claude('one', { ...person }),
    claude('two', { ...person, orgUuid: undefined }), claude('three', { name: 'same', accountUuid: undefined, orgUuid: undefined })];
  const world = await started(t, standIn().own, accounts);
  await settled(world, ['one', 'two', 'three']);
  assert.deepEqual(world.sent.sort(), ['one', 'three', 'two']);
});
