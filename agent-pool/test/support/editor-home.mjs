// Editors in a made-up home: their settings files, their extensions folder, and what Agent Pool keeps about them.
import { existsSync, mkdirSync, readdirSync, readFileSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { createIde } from '../../src/server/ide.mjs';
import { placeEditor, PRODUCTS } from './made-up-editor.mjs';
import { ownHome } from './own-home.mjs';
import './no-internet.mjs';

export const ENV_KEY = 'claudeCode.environmentVariables';
export const PORT = 45999;   // only written into made-up files; nothing listens or connects there
const FOLDERS = {
  vscode: ['Code', '.vscode'], cursor: ['Cursor', '.cursor'], windsurf: ['Windsurf', '.windsurf'],
  trae: ['Trae', '.trae'], kiro: ['Kiro', '.kiro'], 'nova-edit': ['Nova Edit', '.nova-edit'],
};

function userData(home) {
  if (process.platform === 'darwin') return join(home, 'Library', 'Application Support');
  return process.platform === 'win32' ? process.env.APPDATA : process.env.XDG_CONFIG_HOME;
}

/** The extension is there for `id`, so that connecting never runs an editor's program to install it. */
export function addExtension(home, id, version = '2.0.1') {
  mkdirSync(join(home, FOLDERS[id][1], 'extensions', `anthropic.claude-code-${version}`), { recursive: true });
}

/**
 * One editor of a new home. `text` is its settings.json (null: no file, but the folder), `extension` false leaves
 * the extension out, `here` false the program itself.
 */
export function editor(text, { id = 'vscode', extension = true, port = PORT, here = true } = {}) {
  const { home, bin, programs } = ownHome(), data = join(home, 'data');
  if (here) placeEditor(programs, PRODUCTS[id === 'nova-edit' ? 'nova' : id]);
  const file = join(userData(home), FOLDERS[id][0], 'User', 'settings.json');
  mkdirSync(dirname(file), { recursive: true });
  mkdirSync(data);
  if (text !== null) writeFileSync(file, text);
  if (extension) addExtension(home, id);
  const backups = join(data, 'ide-backups'), stateFile = join(data, 'ide-state.json');
  return {
    home, bin, programs, data, file, id, stateFile,
    ide: createIde({ dataDir: data, port: async () => port }),
    fileOf: other => join(userData(home), FOLDERS[other][0], 'User', 'settings.json'),
    read: () => readFileSync(file, 'utf8'),
    state: () => (existsSync(stateFile) ? JSON.parse(readFileSync(stateFile, 'utf8')) : null),
    backups: () => (existsSync(backups) ? readdirSync(backups).sort().map(name => join(backups, name)) : []),
  };
}

/** The variables of the extension in a settings file written as strict JSON apart from comments and last commas. */
export const variables = text => {
  const plain = text.replace(/^\s*\/\/.*$/gm, '').replace(/\/\*[\s\S]*?\*\//g, '').replace(/,(\s*[}\]])/g, '$1').replace(/^\uFEFF/, '');
  return JSON.parse(plain)[ENV_KEY];
};
export const entry = (name, value) => ({ name, value });
export const POOL = entry('ANTHROPIC_BASE_URL', `http://localhost:${PORT}`);
