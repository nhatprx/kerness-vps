// The API of the editor connections. Every editor setting it can reach is in the throwaway home.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { placeEditor, PRODUCTS } from './support/made-up-editor.mjs';
import { apiWorld, checkUnreadable } from './support/api-world.mjs';

const ACTIONS = ['connect', 'disconnect'];
const DEMO = {
  status: 409, body: { error: 'Demo mode: connecting an IDE is disabled (it would point the IDE at a proxy that does not run).' },
};
const NO_ID = { status: 400, body: { error: 'id required' } };
const BEFORE = '{\n  // mine\n  "editor.fontSize": 12\n}\n';

function userFolder(env) {
  if (process.platform === 'darwin') return join(env.HOME, 'Library', 'Application Support', 'Code', 'User');
  return join(process.platform === 'win32' ? env.APPDATA : env.XDG_CONFIG_HOME, 'Code', 'User');
}

// The extension must be there already: without it, connecting would run the editor's own program to install it.
function editor({ env }) {
  mkdirSync(env.AP_EDITOR_ROOTS);
  placeEditor(env.AP_EDITOR_ROOTS, PRODUCTS.vscode);
  mkdirSync(join(env.HOME, '.vscode', 'extensions', 'anthropic.claude-code-1.0.0'), { recursive: true });
  mkdirSync(userFolder(env), { recursive: true });
  writeFileSync(join(userFolder(env), 'settings.json'), BEFORE);
}

test('demo mode refuses without reading the body', async () => {
  const w = await apiWorld({ demo: true, prepare: editor });
  try {
    for (const action of ACTIONS) {
      for (const body of ['', '{', 'null', '{"id":1}', '{"id":"vscode"}', `"${'a'.repeat(70_000)}"`]) {
        assert.deepEqual(await w.post(`/api/ide/${action}`, body), DEMO, `${action} ${body.slice(0, 20)}`);
      }
    }
    assert.equal(readFileSync(join(userFolder(w.env), 'settings.json'), 'utf8'), BEFORE);
  } finally {
    await w.close();
  }
});

async function checkBadBodies(w, action) {
  const path = `/api/ide/${action}`;
  await checkUnreadable(w, path);
  for (const body of ['', '{}', '[]', '"vscode"', '{"id":1}']) assert.deepEqual(await w.post(path, body), NO_ID, `${action} ${body}`);
  const nothing = await w.post(path, 'null');
  assert.equal(nothing.status, 500);
  assert.match(nothing.body.error, /destructure/);
  assert.deepEqual(await w.post(path, { id: 'nope' }), { status: 500, body: { error: 'Unknown IDE: nope' } });
}

async function connectAndBack(w) {
  const file = join(userFolder(w.env), 'settings.json');
  const port = (await w.get('/api/ide')).body.port;
  assert.deepEqual(await w.get('/api/ide/switching'), { status: 200, body: {} });
  const connected = await w.post('/api/ide/connect', { id: 'vscode' });
  assert.equal(connected.status, 200);
  assert.deepEqual(Object.keys(connected.body), ['ok', 'log', 'extension']);
  assert.equal(connected.body.log[0], 'Claude Code extension already installed (1.0.0).');
  const text = readFileSync(file, 'utf8');
  assert(text.includes('// mine'), 'the comment stays');
  assert(text.includes(`"value": "http://localhost:${port}"`));
  assert(existsSync(join(w.data, 'ide-backups')));
  const disconnected = await w.post('/api/ide/disconnect', { id: 'vscode' });
  assert.equal(disconnected.status, 200);
  assert.equal(disconnected.body.ok, true);
  assert.equal(readFileSync(file, 'utf8'), BEFORE);
}

test('bad bodies, then connect and disconnect', async () => {
  const w = await apiWorld({ prepare: editor });
  try {
    for (const action of ACTIONS) await checkBadBodies(w, action);
    assert.equal(readFileSync(join(userFolder(w.env), 'settings.json'), 'utf8'), BEFORE);
    await connectAndBack(w);
    const missing = await w.post('/api/ide/disconnect', { id: 'cursor' });
    assert.deepEqual(missing.body, { ok: true, log: ['Cursor was not connected by Agent Pool: nothing was changed.'] });
  } finally {
    await w.close();
  }
});
