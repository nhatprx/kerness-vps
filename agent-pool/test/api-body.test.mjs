// Bodies that are too large, not JSON, or of the wrong shape, for each POST endpoint.
import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import { apiWorld } from './support/api-world.mjs';

const LIMIT = 64 * 1024;
// Endpoints that read their body. The job ones need a job that is still running.
const READING = ['/api/run', '/api/capture', '/api/accounts/order', '/api/accounts/auto-order', '/api/stop-rule', '/api/awake'];
let w, job;

before(async () => {
  w = await apiWorld();
  job = (await w.post('/api/run', { args: ['help', 'wait'] })).body.id;
});
after(() => w?.close());

const padded = size => `{"x":"${'a'.repeat(size - 8)}"}`;

test('over the limit the connection is dropped without an answer', async () => {
  for (const path of [...READING, `/api/jobs/${job}/stdin`]) {
    assert.deepEqual(await w.post(path, padded(LIMIT + 1)), { reset: true }, path);
  }
  assert.deepEqual(await w.post('/api/rules', padded(1024 * 1024 + 1)), { reset: true });
  assert.equal((await w.get('/api/overview')).status, 200, 'the app goes on');
});

test('the limit itself is accepted, and it counts characters, not bytes', async () => {
  assert.equal(padded(LIMIT).length, LIMIT);
  assert.deepEqual(await w.post('/api/awake', padded(LIMIT)), { status: 200, body: { ok: true } });
  const wide = `{"x":"${'é'.repeat(LIMIT - 8)}"}`;
  assert.equal((await w.post('/api/awake', wide)).status, 200);
  assert.equal((await w.post('/api/rules', padded(1024 * 1024))).status, 400);
});

test('not JSON gets 500 with the message of the parser', async () => {
  for (const path of [...READING, `/api/jobs/${job}/stdin`, '/api/rules']) {
    for (const body of ['{', 'on=1']) {
      const r = await w.post(path, body);
      assert.equal(r.status, 500, path);
      assert.match(r.body.error, /JSON/, path);
    }
  }
});

test('null gets 500, except for the rules', async () => {
  for (const path of [...READING, `/api/jobs/${job}/stdin`]) {
    const r = await w.post(path, 'null');
    assert.equal(r.status, 500, path);
    assert.match(r.body.error, /destructure/i, path);
  }
  const rules = await w.post('/api/rules', 'null');
  assert.equal(rules.status, 400);
  assert.match(rules.body.error, /destructure/i);
});

const CHANGED = 'The account list changed in the meantime. Reload and try again.';
const EMPTY = 'Empty or too long command.';
const shapes = [
  ...['/api/run', '/api/capture'].flatMap(path => [
    [path, '', 400, EMPTY], [path, '[]', 400, EMPTY], [path, '"version"', 400, EMPTY],
    [path, '{"args":"version"}', 400, EMPTY], [path, '{"args":[]}', 400, EMPTY],
    [path, '{"args":[1]}', 400, 'Invalid argument.'], [path, '{"args":["version",null]}', 400, 'Invalid argument.'],
  ]),
  ['/api/accounts/order', '', 409, CHANGED], ['/api/accounts/order', '{"accounts":"x"}', 409, CHANGED],
  ['/api/accounts/order', '{"accounts":[1,2,3,4,5]}', 409, CHANGED],
  ['/api/stop-rule', '', 409, 'Unknown stop mode.'], ['/api/stop-rule', '{"mode":"often"}', 409, 'Unknown stop mode.'],
  ['/api/stop-rule', '{"mode":"all","accounts":"id-a"}', 409, 'Choose at least one account to stop on.'],
  ['/api/accounts/order', `{"accounts":${JSON.stringify([0, 1, 2, 3, 4].map(index => ({ index, name: 'other' })))}}`, 409, CHANGED],
  ['/api/rules', '', 400, 'No rule files given.'], ['/api/rules', '{"files":"x"}', 400, 'No rule files given.'],
  ['/api/rules', '{"files":[null]}', 400, 'A rule file has no name.'],
  ['/api/rules', '{"files":[{"name":"a.md"}]}', 400, 'a.md is empty.'],
  ['/api/rules', '{"files":[{"name":"a.md","text":"a\\u0000"}]}', 400, 'a.md is not a text file.'],
  ['/api/jobs/999/stdin', '{', 404, 'job not running'],
];

test('a wrong shape is refused', async () => {
  for (const [path, body, status, error] of shapes) {
    assert.deepEqual(await w.post(path, body), { status, body: { error } }, `${path} ${body}`);
  }
});

// Odd: the switches take anything and read it as true or false.
test('the switches accept any shape', async () => {
  const ok = { status: 200, body: { ok: true } };
  for (const [body, wanted] of [['', false], ['[]', false], ['{"on":"false"}', true], ['{"on":0}', false], ['"on"', false]]) {
    assert.deepEqual(await w.post('/api/awake', body), ok, body);
    assert.equal((await w.get('/api/overview')).body.awake.wanted, wanted, body);
  }
  for (const [body, on] of [['{"on":"false"}', true], ['', false]]) {
    assert.deepEqual(await w.post('/api/accounts/auto-order', body), ok, body);
    assert.equal((await w.get('/api/overview')).body.autoOrder, on, body);
  }
});

test('proxy start, stop and job kill never read their body', async () => {
  const notRunning = { status: 409, body: { error: 'The proxy is not running.' } };
  for (const body of ['{', 'null', padded(LIMIT + 1)]) {
    assert.deepEqual(await w.post('/api/proxy/stop', body), notRunning);
    assert.deepEqual(await w.post('/api/jobs/999/kill', body), { status: 200, body: { ok: true } });
  }
});
