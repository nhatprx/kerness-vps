// Makes the launcher for editors on Windows (src/windows/*.cs) and puts a Node beside it, in build/windows/. The app
// does it by itself when it runs from source; `npm run build:windows` does it for a package, where the sources are left
// out and nothing is ever compiled. The compiler is the one that is part of Windows.

import { execFile } from 'node:child_process';
import { existsSync, readdirSync, statSync } from 'node:fs';
import { copyFile, mkdir, mkdtemp, rename, rm } from 'node:fs/promises';
import { delimiter, dirname, isAbsolute, join } from 'node:path';
import { promisify } from 'node:util';
import { hasBuilt, LAUNCHER, madeIn, NODE } from './editor-program-windows.mjs';
import { ROOT } from './environment.mjs';

const run = promisify(execFile);
const COMPILER = join(process.env.WINDIR || 'C:\\Windows', 'Microsoft.NET', 'Framework64', 'v4.0.30319', 'csc.exe');
const COMPILE_MS = 60_000, ASK_MS = 5000;
const OLDEST_NODE = 22;        // "engines" in package.json
const WHO = 'JSON.stringify([process.execPath, process.versions.electron ? "" : process.versions.node])';

const sentence = text => text.trim().replace(/\.?$/, '.');

function sourcesIn(root) {
  const dir = join(root, 'src', 'windows');
  return existsSync(dir) ? readdirSync(dir).filter(name => name.endsWith('.cs')).map(name => join(dir, name)) : [];
}
/** Whether this copy of the app has the launcher, or the sources to make it from. */
export const canHaveLauncher = (root = ROOT) => sourcesIn(root).length > 0 || hasBuilt(madeIn(root));

/** Whether the launcher and its Node are there, and it is not older than its sources. */
function upToDate(root) {
  if (!hasBuilt(madeIn(root))) return false;
  const made = statSync(join(madeIn(root), LAUNCHER)).mtimeMs;
  return sourcesIn(root).every(file => statSync(file).mtimeMs <= made);
}

/**
 * The Node that the launcher is to start: this one, or under Electron, which is not a plain Node, the first on the
 * PATH. It is asked for its own path, because what is on the PATH may only be a stand-in of a version manager.
 */
export async function plainNode({ versions = process.versions, path = process.env.PATH } = {}) {
  if (!versions.electron) return { file: process.execPath, version: versions.node };
  const dirs = (path || '').split(delimiter).map(dir => dir.replace(/"/g, '')).filter(isAbsolute);
  for (const program of dirs.map(dir => join(dir, 'node.exe')).filter(existsSync)) {
    try {
      const { stdout } = await run(program, ['-p', WHO], { timeout: ASK_MS, windowsHide: true });
      const [file, version] = JSON.parse(stdout);
      if (parseInt(version, 10) >= OLDEST_NODE) return { file, version };
    } catch { /* it does not run, or is no Node: the next one */ }
  }
  throw new Error(`No Node ${OLDEST_NODE} or newer was found on the PATH. Install it from https://nodejs.org, then open Agent Pool again.`);
}

async function compile(root, to) {
  if (!existsSync(COMPILER)) {
    throw new Error(`The C# compiler of Windows is missing (${COMPILER}). Turn on .NET Framework 4.8 in the features of Windows.`);
  }
  try {
    await run(COMPILER, ['/nologo', '/utf8output', '/target:winexe', '/platform:x64', '/optimize+', '/warnaserror+',
      `/out:${to}`, ...sourcesIn(root)], { timeout: COMPILE_MS, windowsHide: true });
  } catch (e) {
    const said = `${e.stdout || ''}`.split(/\r?\n/).find(line => line.trim()) || e.message.split('\n')[0];
    throw new Error(`The C# compiler of Windows stopped: ${sentence(said)} Correct that, or get the source again.`);
  }
}

/** Makes all of it aside and moves it in place, the launcher last: what was cut short is never taken for a good one. */
export async function buildLauncher({ root = ROOT, node }) {
  const made = madeIn(root), name = `node-${/^[\d.]+/.exec(node.version)[0]}.exe`;
  await mkdir(made, { recursive: true });
  const aside = await mkdtemp(join(made, 'making-'));
  try {
    await compile(root, join(aside, LAUNCHER));
    await copyFile(node.file, join(aside, name));
    const licence = join(dirname(node.file), 'LICENSE');
    if (existsSync(licence)) await copyFile(licence, join(made, 'node-LICENSE'));
    await rename(join(aside, name), join(made, name));
    for (const old of readdirSync(made).filter(n => NODE.test(n) && n !== name)) await rm(join(made, old), { force: true });
    await rename(join(aside, LAUNCHER), join(made, LAUNCHER));
  } finally {
    await rm(aside, { recursive: true, force: true });
  }
}

/** Sees to it that the launcher is there and not older than its sources. Rejects with what to do, in words for the user. */
export async function ensureLauncher({ root = ROOT, findNode = plainNode } = {}) {
  if (upToDate(root)) return;
  if (!sourcesIn(root).length) {
    throw new Error('The program for editors is missing from this copy of Agent Pool, most often because antivirus took it away. '
      + 'Install Agent Pool again.');
  }
  try {
    await buildLauncher({ root, node: await findNode() });
  } catch (e) {
    if (upToDate(root)) return;          // another copy of the app made it meanwhile
    throw new Error(`The program for editors could not be made. ${sentence(e.message)}`);
  }
}
