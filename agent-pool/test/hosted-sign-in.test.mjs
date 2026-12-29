// On a server the browser is somewhere else: what a sign-in ends with is carried over by hand, or by vps-connect.
import { after, before, test } from 'node:test';
import assert from 'node:assert/strict';
import { existsSync } from 'node:fs';
import { ask, hostedWorld } from './support/hosted-world.mjs';

const CALLBACK = 'http://localhost:1455/auth/callback';
let w;
before(async () => { w = await hostedWorld({ config: { accounts: [] } }); });
after(() => w?.close());

/** Opens a sign-in at OpenAI; `state` is the one in its link. */
async function codex(world = w) {
  const job = await world.job(['login', '--codex']);
  if (!job.id) return job;
  const [link] = await job.says(/https:\/\/auth\.openai\.com\/\S+/);
  await job.says(/Paste the address here/);
  return Object.assign(job, { state: new URL(link).searchParams.get('state') });
}
const names = () => w.config().accounts.map(a => a.name);

test('Codex: the address of the page that does not load, also without localhost or http', async () => {
  for (const start of [CALLBACK, 'localhost:1455/auth/callback', 'http://127.0.0.1:1455/auth/callback']) {
    const job = await codex();
    await job.answer(`${start}?code=good-code&state=${job.state}`);
    const { exit, said } = await job.ended();
    assert.equal(exit, 0, said);
    assert(names().some(n => n.includes('codex@example.com')), JSON.stringify(names()));
  }
  assert.equal(w.config().accounts.length, 1, 'the same account each time');
});

test('Codex: what vps-connect brings back finishes it, and an answer to another sign-in does not', async () => {
  const job = await codex();
  assert.equal((await ask(1455, '/auth/callback?code=good-code&state=other')).status, 400);
  assert.equal(job.exit, undefined, 'it still waits');
  assert.equal((await ask(1455, `/auth/callback?code=good-code&state=${job.state}`)).status, 200);
  assert.equal((await job.ended()).exit, 0, job.said);
});

test('Codex: a wrong address is explained, and the next one still counts', async () => {
  const job = await codex();
  await job.answer(`${CALLBACK}?code=good-code&state=of-an-older-attempt`);
  await job.says(/from a different sign-in attempt[^\n]*\nPaste the address here/);
  await job.answer('good-code');
  await job.says(/That is not the sign-in address[^\n]*\nPaste the address here/);
  assert.equal(job.exit, undefined);
  await job.answer(`${CALLBACK}?code=good-code&state=${job.state}`);
  assert.equal((await job.ended()).exit, 0, job.said);
});

test('Codex: a second sign-in waits for the first, which can be cancelled', async () => {
  const first = await codex();
  const refused = await w.job(['login', '--codex']);
  assert.equal(refused.status, 409);
  assert.match(refused.body.error, /Another Codex sign-in is open/);
  assert.equal((await w.job(['login', '--codex', '--name', 'x'])).status, 409);
  await w.post(`/api/jobs/${first.id}/kill`);
  const second = await codex();                      // at once, the port is free again
  assert.doesNotMatch(second.said, /in use|cannot hand/);
  await second.answer(`${CALLBACK}?code=wrong-code&state=${second.state}`);
  const { exit, said } = await second.ended();
  assert.equal(exit, 1);
  assert.match(said, /Codex login failed/);
});

test('Codex: a sign-in nobody finishes ends after five minutes and says so', async t => {
  const quick = await hostedWorld({ preloads: ['five-minutes.mjs'] });
  t.after(quick.close);
  const job = await codex(quick);
  const { exit, said } = await job.ended();
  assert.equal(exit, 1);
  assert.match(said, /Codex login failed: [^\n]*timed out/i);
});

test('Claude: the code from the page is taken, and a wrong one ends the command with an error', async () => {
  const good = await w.job(['login', '--token']);
  await good.says(/https:\/\/\S*oauth\/authorize\S*/);
  await good.says(/Paste authorization code/);
  const state = new URL(good.said.match(/https:\/\/\S*oauth\/authorize\S*/)[0]).searchParams.get('state');
  await good.answer(`good-code#${state}`);
  assert.equal((await good.ended()).exit, 0, good.said);
  assert(names().includes('claude@example.com'), JSON.stringify(names()));
  await w.up();

  const bad = await w.job(['login', '--token']);
  await bad.says(/Paste authorization code/);
  await bad.answer('wrong-code');
  const { exit, said } = await bad.ended();
  assert.equal(exit, 1);
  assert.match(said, /OAuth login failed/);
});

test('an account signed in to while the proxy runs is used without a restart', async () => {
  const r = await w.message(await w.device('Laptop'));
  assert.equal(r.status, 200, r.text);
  assert.equal(JSON.parse(r.text).by, 'Bearer access-new');
});

test('nothing of this went to anybody outside', () => assert.equal(existsSync(w.refusedLog), false));
