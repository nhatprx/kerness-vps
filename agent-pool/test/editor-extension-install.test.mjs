// Installing the Claude Code extension with the editor's own program, on Windows too, where that is a .cmd file.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { mkdirSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { installCommand, installExtension } from '../src/server/editor-extension.mjs';
import { throwawayFolder } from './support/cleanup.mjs';

const ARGS = ['--install-extension', 'anthropic.claude-code'], WINDOWS = process.platform === 'win32';

test('only a .cmd file goes through the shell, in quotes', () => {
  const cmd = 'C:\\Users\\A B\\VS Code\\bin\\code.cmd';
  assert.deepEqual(installCommand(cmd, true), { file: `"${cmd}"`, args: ARGS, shell: true });
  assert.deepEqual(installCommand('C:\\code.exe', true), { file: 'C:\\code.exe', args: ARGS, shell: false });
  assert.deepEqual(installCommand('/opt/code.cmd', false), { file: '/opt/code.cmd', args: ARGS, shell: false });
});

test('a program in a folder with spaces is run', async () => {
  const bin = join(throwawayFolder(), 'VS Code & more'), cli = join(bin, WINDOWS ? 'code.cmd' : 'code');
  mkdirSync(bin);
  writeFileSync(cli, WINDOWS ? '@echo got %*\r\n' : '#!/bin/sh\necho "got $*"\n', { mode: 0o755 });
  assert.deepEqual(await installExtension(cli), { ok: true, out: `got ${ARGS.join(' ')}` });
});

test('a program that cannot be started is said so', async () => {
  const { ok, out } = await installExtension(join(throwawayFolder(), 'none'));
  assert.equal(ok, false);
  assert.match(out, /ENOENT/);
});
