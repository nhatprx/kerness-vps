// The files the page loads: all of them are handed out, nothing else is, and the modules fit together.
import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import { readdirSync, readFileSync } from 'node:fs';
import { dirname, join, sep } from 'node:path';
import { ROOT } from './support/app-server.mjs';
import { apiWorld } from './support/api-world.mjs';

const UI = join(ROOT, 'src', 'ui'), NONE = { 'x-ui-token': undefined };
const list = (folder, end) => readdirSync(join(UI, folder), { recursive: true })
  .filter(f => f.endsWith(end)).map(f => `/${folder}/${f.split(sep).join('/')}`);
const styles = list('css', '.css'), modules = list('js', '.mjs'), scripts = list('js', '.js');
let w;

before(async () => { w = await apiWorld(); });
after(() => w?.close());

test('the page has all its parts and loads every style', async () => {
  const { text } = await w.raw({ path: '/', headers: NONE });
  assert(!text.includes('<!-- part:'), 'a part is missing');
  for (const id of ['btnProxy', 'acctList', 'outModal', 'drawer', 'settingsModal', 'remoteBox', 'tgBox', 'detailModal', 'dlg']) {
    assert.equal(text.split(`id="${id}"`).length, 2, id);
  }
  const linked = [...text.matchAll(/<link rel="stylesheet" href="([^"]+)">/g)].map(m => m[1]);
  assert.deepEqual(linked.toSorted(), styles.toSorted());
  const plain = [...text.matchAll(/<script src="([^"]+)"><\/script>/g)];
  assert.deepEqual(plain.map(m => m[1]), scripts);
  assert(plain[0].index < text.indexOf('<link rel="stylesheet"'), 'the theme is set before anything is painted');
});

test('the page says which version it is', async () => {
  const { text } = await w.raw({ path: '/', headers: NONE });
  const { version } = JSON.parse(readFileSync(join(ROOT, 'package.json'), 'utf8'));
  assert(text.includes(`<small id="appVersion" data-local>v${version}</small>`));
});

test('the fonts the styles name and the logo are handed out', async () => {
  const theme = readFileSync(join(UI, 'css', 'theme.css'), 'utf8'), fonts = [...theme.matchAll(/url\((\/fonts\/[^)]+)\)/g)].map(m => m[1]);
  assert.equal(fonts.length, 3);
  for (const path of [...fonts, '/logo.svg', '/favicon.svg']) {
    const r = await w.raw({ path, headers: NONE });
    assert.equal(r.status, 200, path);
    assert.equal(r.headers['content-type'], path.endsWith('.svg') ? 'image/svg+xml' : 'font/woff2', path);
  }
});

test('styles and modules need no token, are never kept, and do not hold the token', async () => {
  for (const path of [...styles, ...modules, ...scripts]) {
    const r = await w.raw({ path, headers: NONE });
    assert.equal(r.status, 200, path);
    assert.equal(r.headers['content-type'], `text/${path.endsWith('.css') ? 'css' : 'javascript'}; charset=utf-8`, path);
    assert.equal(r.headers['cache-control'], 'no-store', path);
    assert.equal(r.headers['x-content-type-options'], 'nosniff', path);
    assert(!r.text.includes(w.token), path);
  }
});

test('nothing outside the list is reachable', async () => {
  const paths = [
    '/js/../../server/server.mjs', '/js/%2e%2e/%2e%2e/server/server.mjs', '/js/..%2f..%2fserver%2fserver.mjs',
    '/js/..%5c..%5cserver%5cserver.mjs', '/js/main.mjs%00', '//js/main.mjs', '/js', '/js/', '/js/base', '/css/',
    '/html/header.html', '/server/server.mjs', '/package.json', '/__proto__', '/constructor',
  ];
  for (const path of paths) assert.equal((await w.raw({ path, headers: NONE })).status, 404, path);
  assert.equal((await w.raw({ method: 'POST', path: '/js/main.mjs' })).status, 404);
  assert.equal((await w.raw({ path: '/js/main.mjs', headers: { host: 'evil.example' } })).status, 403);
});

const IMPORT = /import (?:\{([^}]*)\} from )?'([^']+)'/g;
const EXPORT = /export (?:async )?(?:const|let|function) ([\w$]+)/g;
function readModule(path) {
  const text = readFileSync(join(UI, path), 'utf8');
  const imports = [...text.matchAll(IMPORT)].map(([, names, from]) => ({
    from: join(dirname(path), from).split(sep).join('/'),
    names: (names || '').split(',').map(n => n.trim()).filter(Boolean),
  }));
  return { imports, exports: new Set([...text.matchAll(EXPORT)].map(m => m[1])) };
}

test('modules import what exists, without going round in circles', () => {
  const all = new Map(modules.map(path => [path, readModule(path)])), done = new Set();
  function visit(path, above) {
    assert(!above.includes(path), `circle: ${[...above, path].join(' > ')}`);
    if (done.has(path)) return;
    for (const { from, names } of all.get(path).imports) {
      assert(all.has(from), `${path} imports ${from}`);
      for (const name of names) assert(all.get(from).exports.has(name), `${path} imports ${name} from ${from}`);
      visit(from, [...above, path]);
    }
    done.add(path);
  }
  visit('/js/main.mjs', []);
  assert.deepEqual([...done].toSorted(), modules.toSorted(), 'every module is used');
});
