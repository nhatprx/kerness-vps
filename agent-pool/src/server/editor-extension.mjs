// The Claude Code extension of an editor: where it is, which version, and installing it.

import { spawn } from 'node:child_process';
import { existsSync } from 'node:fs';
import { readdir } from 'node:fs/promises';
import { homedir, platform } from 'node:os';
import { join } from 'node:path';

export const EXTENSION_ID = 'anthropic.claude-code';
const INSTALL_LIMIT = 180_000;
const byVersion = (a, b) => a.localeCompare(b, 'en', { numeric: true });

/**
 * @param folder the editor's extensions folder, under the home folder
 * @returns { version, program } of the newest one, or null; `program` is its Claude Code, or null
 */
export async function findExtension(folder) {
  const dir = join(homedir(), folder);
  let names;
  try { names = await readdir(dir); } catch { return null; }   // the editor has no extensions
  const name = names.filter(n => n.toLowerCase().startsWith(`${EXTENSION_ID}-`)).sort(byVersion).pop();
  if (!name) return null;
  const program = join(dir, name, 'resources', 'native-binary', platform() === 'win32' ? 'claude.exe' : 'claude');
  return {
    version: name.slice(EXTENSION_ID.length + 1).match(/^\d+(\.\d+)*/)?.[0] || 'installed',
    program: existsSync(program) ? program : null,
  };
}

/** How to start `cli`. On Windows it is a .cmd file, which only a shell can run, and its path may hold spaces. */
export function installCommand(cli, windows = platform() === 'win32', args = ['--install-extension', EXTENSION_ID]) {
  const shell = windows && /\.(cmd|bat)$/i.test(cli);
  return { file: shell ? `"${cli}"` : cli, args, shell };
}

/** Installs it with `cli`, the editor's own program. @returns { ok, out } */
export const installExtension = cli => runEditor(cli);

/** Has the extension in an editor. @returns what findExtension() gives, or null when it is not there and could not be installed */
export async function ensureExtension(ide, log) {
  const installed = await findExtension(ide.ext);
  if (installed) {
    log.push(`Claude Code extension already installed (${installed.version}).`);
    return installed;
  }
  if (!ide.cli) {
    log.push(`Claude Code extension is not installed and the ${ide.name} command line was not found: `
      + `install "${EXTENSION_ID}" from the Extensions panel.`);
    return null;
  }
  log.push(`$ ${ide.bin} --install-extension ${EXTENSION_ID}`);
  const r = await installExtension(ide.cli);
  if (r.out) log.push(r.out);
  if (!r.ok) {
    log.push('Could not install the extension automatically: '
      + `install "${EXTENSION_ID}" from the ${ide.name} Extensions panel.`);
  }
  return findExtension(ide.ext);
}

/** Runs the editor's own program, with the arguments `what`, or to install Claude Code's extension. @returns { ok, out } */
export function runEditor(cli, what) {
  const { file, args, shell } = installCommand(cli, undefined, what);
  return new Promise(res => {
    const env = { ...process.env, ELECTRON_RUN_AS_NODE: undefined };
    const c = spawn(file, args, { stdio: ['ignore', 'pipe', 'pipe'], env, shell, windowsHide: true });
    let out = '';
    const add = d => { out += d; };
    const t = setTimeout(() => {
      c.kill('SIGTERM');
      out += '\n(timed out after 3 minutes)';
    }, INSTALL_LIMIT);
    c.stdout.on('data', add);
    c.stderr.on('data', add);
    c.on('error', e => {
      clearTimeout(t);
      res({ ok: false, out: e.message });
    });
    c.on('close', code => {
      clearTimeout(t);
      res({ ok: code === 0, out: out.trim() });
    });
  });
}
