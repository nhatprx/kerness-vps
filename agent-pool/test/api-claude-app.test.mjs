// The API of the Claude app's connection. Its folders are in the throwaway home.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { existsSync, mkdirSync } from 'node:fs';
import { join } from 'node:path';
import { apiWorld } from './support/api-world.mjs';

const base = env => (process.platform === 'darwin' ? join(env.HOME, 'Library', 'Application Support') : env.XDG_CONFIG_HOME);
const prepare = ({ env }) => mkdirSync(join(base(env), 'Claude'), { recursive: true });
const skip = process.platform === 'win32' ? 'the folders of Windows are not looked for here' : false;

test('connect and back', { skip }, async () => {
  const w = await apiWorld({ prepare });
  try {
    assert.deepEqual((await w.get('/api/claude-app')).body, { demo: false, installed: true, state: 'none', outdated: false, managed: false, error: null });
    assert.deepEqual(await w.post('/api/claude-app/connect', {}), { status: 200, body: { ok: true } });
    assert.equal((await w.get('/api/claude-app')).body.state, 'connected');
    assert.deepEqual(await w.post('/api/claude-app/disconnect', {}), { status: 200, body: { ok: true } });
    assert.equal((await w.get('/api/claude-app')).body.state, 'none');
  } finally {
    await w.close();
  }
});

test('demo mode refuses and writes nothing', { skip }, async () => {
  const w = await apiWorld({ demo: true, prepare });
  try {
    for (const action of ['connect', 'disconnect']) assert.equal((await w.post(`/api/claude-app/${action}`, {})).status, 409);
    assert.equal(existsSync(join(base(w.env), 'Claude-3p')), false);
  } finally {
    await w.close();
  }
});
