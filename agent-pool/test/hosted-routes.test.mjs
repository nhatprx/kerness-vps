// On a server: every route was looked at, and the ones that are switched off do nothing at all.
import { after, before, test } from 'node:test';
import assert from 'node:assert/strict';
import { readdirSync, readFileSync, statSync } from 'node:fs';
import { join } from 'node:path';
import { ROOT } from './support/app-server.mjs';
import { hostedWorld } from './support/hosted-world.mjs';

process.env.AP_HOSTED = '1';
const { ALLOWED, SWITCHED_OFF } = await import('../src/server/hosted.mjs');
const API = join(ROOT, 'src', 'server', 'api');

/** The paths a route answers, with N for a number: `^/api/x/(a|b)$` gives two. */
function pathsOf(path) {
  if (typeof path === 'string') return [path];
  const plain = path.source.replace(/^\^|\$$/g, '').replaceAll('\\/', '/').replaceAll('(\\d+)', 'N');
  const [, start, names, end] = plain.match(/^([^(]*)\(([^)]*)\)(.*)$/) || [null, plain, '', ''];
  return names.split('|').map(name => start + name + end);
}
async function routes() {
  const all = [];
  for (const name of readdirSync(API)) {
    for (const make of Object.values(await import(join(API, name)))) {
      for (const [method, path] of make({})) all.push(...pathsOf(path).map(p => `${method} ${p}`));
    }
  }
  return all;
}
/** Every file below a folder, with its size and time. */
const files = dir => readdirSync(dir, { recursive: true, withFileTypes: true }).filter(f => f.isFile()).map(f => {
  const path = join(f.parentPath, f.name), { size, mtimeMs } = statSync(path);
  return `${path} ${size} ${mtimeMs}`;
}).sort();

let w;
before(async () => { w = await hostedWorld(); });
after(() => w?.close());

test('every route is either allowed or switched off, and both lists hold nothing else', async () => {
  const all = await routes();
  assert(all.length > 30, 'the routes were found');
  assert.deepEqual(all.toSorted(), [...ALLOWED, ...SWITCHED_OFF].toSorted());
  assert.equal(new Set(all).size, all.length, 'none is on both');
  const server = readFileSync(join(ROOT, 'src', 'server', 'server.mjs'), 'utf8');
  for (const name of readdirSync(API)) assert(server.includes(`./api/${name}`), name);
});

test('what is switched off answers 404 and writes nothing', async () => {
  const before = [files(w.home), files(w.data)];
  for (const route of SWITCHED_OFF) {
    const [method, path] = route.split(' ');
    const r = method === 'GET' ? await w.get(path) : await w.post(path, { on: true, id: 'vscode', hostname: 'pool.example.com' });
    assert.deepEqual(r, { status: 404, body: { error: 'not found' } }, route);
  }
  assert.deepEqual([files(w.home), files(w.data)], before);
});

test('what is allowed is there', async () => {
  for (const route of ALLOWED) {
    const [method, path] = route.split(' ');
    if (method === 'GET' && !path.endsWith('/stream')) assert.equal((await w.get(path)).status, 200, route);
  }
  assert.equal((await w.get('/api/jobs/7/stream')).body.error, 'no job');
});

test('other spellings of a switched-off route are not let in', async () => {
  for (const path of ['/api/awake/', '//api/awake', '/api/%61wake', '/API/awake', '/api/remote/../awake', '/api/jobs/1/../../awake']) {
    assert.equal((await w.post(path, { on: true })).status, 404, path);
  }
});

test('commands about this computer are refused, as is taking over its sign-in', async () => {
  for (const args of [['import'], ['service', 'install'], ['update'], ['run']]) {
    const r = await w.post('/api/run', { args });
    assert.equal(r.status, 400, args.join(' '));
    assert.match(r.body.error, /blocked|would replace|not allowed/);
  }
});

test('the page wants its host name and its token, like everywhere', async () => {
  assert.equal((await w.page('/', { headers: { host: 'pool.example.com' } })).status, 403);
  assert.equal((await w.page('/api/overview', { headers: { 'x-ui-token': 'wrong' } })).status, 401);
});

test('without AP_HOSTED nothing is switched off', async () => {
  const { execFileSync } = await import('node:child_process');
  const { AP_HOSTED: _, ...env } = process.env;
  const code = `import('${join(ROOT, 'src', 'server', 'hosted.mjs')}').then(m => console.log(m.isAllowed('POST', '/api/awake')))`;
  assert.equal(execFileSync(process.execPath, ['-e', code], { env, encoding: 'utf8' }).trim(), 'true');
});
