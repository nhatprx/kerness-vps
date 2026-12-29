// What is printed when the start fails: words for the user, and the place in the code only for a mistake in it.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { mkdirSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { pathToFileURL } from 'node:url';
import { isolatedEnv, ROOT } from './support/app-server.mjs';
import { freePort, throwawayFolder } from './support/cleanup.mjs';

async function startWith(config) {
  const dir = throwawayFolder(), data = join(dir, 'data'), file = join(data, 'agent-pool.json');
  mkdirSync(data);
  writeFileSync(file, config);
  const env = { ...isolatedEnv(dir), AP_DATA_DIR: data, UI_PORT: String(await freePort()), TC_PORT: String(await freePort()) };
  const server = join(ROOT, 'src', 'server', 'server.mjs');
  const { status, stderr } = spawnSync(process.execPath, [server], { env, encoding: 'utf8', timeout: 20_000 });
  return { status, stderr, file };
}

for (const config of ['{"proxy":{"apiKey": made-up-key}}', '{"proxy":\n  {"apiKey":"made-up-key",}}', '']) {
  test(`a config that is not JSON is named, without what is in it (${JSON.stringify(config)})`, async () => {
    const { status, stderr, file } = await startWith(config);
    assert.equal(status, 1);
    assert(stderr.startsWith(`${file} is not valid JSON`), stderr);
    assert.match(stderr, /^[^\n]*Correct it, or put a backup in its place, and start again\.\n$/);
    assert(!stderr.includes('made-up'), stderr);
  });
}

/** What is printed when a step of the start throws what `expression` makes. */
function printed(expression) {
  const module = pathToFileURL(join(ROOT, 'src', 'server', 'shutdown.mjs')).href;
  const script = `import { CannotStart, startUp } from ${JSON.stringify(module)};
    startUp([function badStep() { throw ${expression}; }]);`;
  const { status, stderr } = spawnSync(process.execPath, ['--input-type=module', '-e', script], { encoding: 'utf8', timeout: 20_000 });
  assert.equal(status, 1);
  return stderr;
}

test('a mistake in the code is printed with its place', () => {
  assert.match(printed('new TypeError("x is not a function")'), /^TypeError: x is not a function\n\s+at badStep /);
  assert.match(printed('new Error("odd")'), /^Error: odd\n\s+at badStep /);
});

test('an error of the app or of the system is printed as its message only', () => {
  assert.equal(printed('new CannotStart("The port is busy.")'), 'The port is busy.\n');
  assert.equal(printed('Object.assign(new Error("no space left"), { code: "ENOSPC" })'), 'no space left\n');
});
