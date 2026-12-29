// The editor's setting that has Claude Code start through our program: added and removed in a made-up settings file.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { _jsonc, createIde } from '../src/server/ide.mjs';
import { freePort, throwawayFolder } from './support/cleanup.mjs';

const KEY = 'claudeCode.claudeProcessWrapper';
const settings = port => `{
  // Made up, with what a real file has: comments, trailing commas and keys that are not ours.
  "editor.fontSize": 14,
  "claudeCode.environmentVariables": [
    { "name": "ANTHROPIC_BASE_URL", "value": "http://localhost:${port}" },
  ],
  /* kept as it is */
  "files.exclude": { "**/out": true, },
  "window.zoomLevel": 1,
}
`;

// An editor that is connected to the pool, in a home of its own.
async function connectedEditor() {
  const home = throwawayFolder(), port = await freePort();
  Object.assign(process.env, { HOME: home, USERPROFILE: home, APPDATA: join(home, 'AppData'), XDG_CONFIG_HOME: join(home, '.config') });
  const user = {
    darwin: join(home, 'Library', 'Application Support'), win32: process.env.APPDATA,
  }[process.platform] ?? process.env.XDG_CONFIG_HOME;
  const file = join(user, 'Code', 'User', 'settings.json');
  mkdirSync(dirname(file), { recursive: true });
  writeFileSync(file, settings(port));
  const read = () => readFileSync(file, 'utf8');
  return {
    file, read,
    ide: createIde({ dataDir: home, port: async () => port }),
    wrapper: () => _jsonc.parseValue(read())[KEY],
  };
}
const withoutLastComma = text => text.replace(/,(\s*})\s*$/, '$1').trim();

test('our program is set and removed, and the rest of the file stays', async () => {
  const { ide, read, wrapper } = await connectedEditor();
  const before = read();
  assert.deepEqual(await ide.wrap('/x y/c.sh', '/x y/c.sh'), []);
  assert.equal(wrapper(), '/x y/c.sh');
  await ide.wrap(null, '/x y/c.sh');
  assert.equal(wrapper(), undefined);
  assert.equal(withoutLastComma(read()), withoutLastComma(before));
});

test('a program the user set is left alone, and the editor is named', async () => {
  const { ide, file, read, wrapper } = await connectedEditor();
  writeFileSync(file, _jsonc.setMember(read(), '/mine', KEY));
  assert.deepEqual(await ide.wrap('/x', '/x'), ['VS Code']);
  assert.equal(wrapper(), '/mine');
});
