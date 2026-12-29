// The editors that can run the Claude Code extension: those on this computer, and where they keep their settings.

import { createHash } from 'node:crypto';
import { homedir, platform } from 'node:os';
import { join } from 'node:path';
import { onPath, scanEditors } from './editor-scan.mjs';

// Names people know them by. id, name, CLI name, user-data folder, extensions folder (under ~). Others are found all the same.
const KNOWN = [
  { id: 'vscode', name: 'VS Code', bin: 'code', dir: 'Code', ext: '.vscode/extensions' },
  { id: 'vscode-insiders', name: 'VS Code Insiders', bin: 'code-insiders', dir: 'Code - Insiders', ext: '.vscode-insiders/extensions' },
  { id: 'cursor', name: 'Cursor', bin: 'cursor', dir: 'Cursor', ext: '.cursor/extensions' },
  { id: 'windsurf', name: 'Windsurf', bin: 'windsurf', dir: 'Windsurf', ext: '.windsurf/extensions' },
  { id: 'vscodium', name: 'VSCodium', bin: 'codium', dir: 'VSCodium', ext: '.vscode-oss/extensions' },
  { id: 'antigravity', name: 'Antigravity', bin: 'antigravity', dir: 'Antigravity', ext: '.antigravity/extensions' },
  { id: 'kiro', name: 'Kiro', bin: 'kiro', dir: 'Kiro', ext: '.kiro/extensions' },
  { id: 'trae', name: 'Trae', bin: 'trae', dir: 'Trae', ext: '.trae/extensions' },
];
export const SUPPORTED = KNOWN.map(i => i.name);

/** Stays the same from one scan to the next: what was changed in an editor is kept under it. */
function idOf(dir) {
  const slug = dir.toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-|-$/g, '');
  const id = slug || createHash('sha256').update(dir).digest('hex').slice(0, 12);
  return KNOWN.some(k => k.id === id) ? `other-${id}` : id;
}

/**
 * Every editor there is a name for, and every other one found here: { id, name, bin, dir, ext, cli, program, root }.
 * `program` is null for one that is not found here, `cli` when its command line is not.
 */
export async function allEditors() {
  const found = await scanEditors(KNOWN.map(k => k.bin));
  const known = await Promise.all(KNOWN.map(async ide => {
    const here = found.find(f => f.dir === ide.dir);
    if (!here) return { ...ide, cli: await onPath(ide.bin), program: null, root: null };
    return { ...here, id: ide.id, name: ide.name, bin: ide.bin, cli: here.cli ?? await onPath(ide.bin) };
  }));
  const others = found.filter(f => !KNOWN.some(k => k.dir === f.dir)).map(f => ({ ...f, id: idOf(f.dir) }));
  const byName = others.sort((a, b) => a.name.localeCompare(b.name, 'en'));
  return [...known, ...byName.filter((ide, i) => byName.findIndex(o => o.id === ide.id) === i)];
}

export function userDir(ide) {
  const home = homedir();
  if (platform() === 'darwin') return join(home, 'Library', 'Application Support', ide.dir, 'User');
  if (platform() === 'win32') return join(process.env.APPDATA || join(home, 'AppData', 'Roaming'), ide.dir, 'User');
  return join(process.env.XDG_CONFIG_HOME || join(home, '.config'), ide.dir, 'User');
}

/** Whether an editor runs, by the command lines of all processes. @param all processes(), or null */
export const isRunning = (ide, all) => !!ide.program && !!all && [...all.values()].some(p => p.line.startsWith(ide.program));
