// An editor built on VS Code as it lies on the disk, without anything that could run.
import { mkdirSync, realpathSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';

const MAC = process.platform === 'darwin', WIN = process.platform === 'win32';
/** What product.json says of the editors the tests use. */
const product = (nameShort, applicationName, dataFolderName, nameLong = nameShort) => (
  { nameShort, nameLong, applicationName, dataFolderName, urlProtocol: applicationName });
export const PRODUCTS = {
  vscode: product('Code', 'code', '.vscode', 'Visual Studio Code'),
  cursor: product('Cursor', 'cursor', '.cursor'),
  windsurf: product('Windsurf', 'windsurf', '.windsurf'),
  vscodium: product('VSCodium', 'codium', '.vscode-oss'),
  kiro: product('Kiro', 'kiro', '.kiro'),
  trae: product('Trae', 'trae', '.trae'),
  nova: product('Nova Edit', 'nova', '.nova-edit', 'Nova Editor'),
};

/**
 * @param roots a folder that programs are in @param about what product.json says, or its text
 * @param version the folder in between that Windows can have @param cli a script for its command line, or null
 * @returns { program, root, cli }
 */
export function placeEditor(roots, about, { folder = about.nameLong ?? 'Broken', version = '', cli = null } = {}) {
  const program = join(roots, MAC ? `${folder}.app` : folder);
  const root = MAC ? join(program, 'Contents', 'Resources', 'app') : join(program, version, 'resources', 'app');
  const bin = MAC ? join(root, 'bin') : join(program, 'bin');
  mkdirSync(root, { recursive: true });
  writeFileSync(join(root, 'product.json'), typeof about === 'string' ? about : JSON.stringify(about));
  const file = join(bin, `${about.applicationName}${WIN ? '.cmd' : ''}`);
  if (cli !== null) {
    mkdirSync(bin, { recursive: true });
    writeFileSync(file, cli, { mode: 0o755 });
  }
  return { program: realpathSync(program), root: realpathSync(root), cli: cli === null ? null : file };
}
