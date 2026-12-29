// The program for editors on Windows: a launcher (src/windows/claude-in-editor.cs) and a Node of its own. Both are
// copied out of the app's folder, because the installer ends everything that runs from there: with the app's own
// program, each update would end the agents in the editor. Made by windows-launcher-build.mjs.

import { execFile } from 'node:child_process';
import { existsSync, readdirSync } from 'node:fs';
import { copyFile, readdir, readFile, rename, rm, stat, writeFile } from 'node:fs/promises';
import { basename, dirname, join } from 'node:path';
import { ROOT } from './environment.mjs';

export const LAUNCHER = 'claude-in-editor.exe', NODE = /^node-[\d.]+\.exe$/;
/** Where a copy of the app has the launcher and its Node. */
export const madeIn = root => join(root, 'build', 'windows');
const ASIDE = '.old-';
const PAUSES_MS = [1000, 3000];      // before it is tried again: a busy computer or antivirus can stop it once
const TRIAL_MS = 20_000;       // antivirus may look at a new program first
const COMPLAINT = /^claude-in-editor: (.+)$/m;      // what the launcher says of itself, see src/windows/claude-in-editor.cs

const nodeIn = dir => existsSync(dir) ? readdirSync(dir).find(name => NODE.test(name)) : null;
export const hasBuilt = made => existsSync(join(made, LAUNCHER)) && !!nodeIn(made);

const sizeOf = file => stat(file).then(s => s.size, () => null);
async function same(a, b) {
  if (await sizeOf(a) !== await sizeOf(b)) return false;
  return (await readFile(a)).equals(await readFile(b));
}

/** Replaces a program, also while it runs: then it cannot be written to, but it can be renamed. */
export async function replaceProgram(from, to) {
  if (await same(from, to)) return;
  await copyFile(from, `${to}.tmp`);
  const aside = `${to}${ASIDE}${Date.now()}`, had = existsSync(to);
  if (had) await rename(to, aside);
  try {
    await rename(`${to}.tmp`, to);
  } catch (e) {
    if (had) await rename(aside, to);
    throw e;
  }
}

/** Removes what is not used any more. What still runs cannot be deleted, and goes the next time. */
async function tidy(dir, node) {
  const old = (await readdir(dir)).filter(name => name.includes(`.exe${ASIDE}`) || (NODE.test(name) && name !== node));
  for (const name of old) await rm(join(dir, name), { force: true }).catch(() => null);
}

/** Runs a harmless program the way the editor runs Claude Code. */
function tryOut(program, node) {
  return new Promise((ok, no) => {
    const args = [node, '-p', '"it runs"', '--', '--input-format', 'stream-json'];
    const child = execFile(program, args, { timeout: TRIAL_MS, windowsHide: true }, (error, out, err) => {
      // The launcher says so itself when it could not tie the agent to its own life: then a killed tab would
      // leave the agent running, which is worse than having no way into the editor at all.
      const said = COMPLAINT.exec(err || '');
      if (said) return no(new Error(`The program for editors does not end its agent with the editor's tab: ${said[1]}`));
      if (!error && out.trim() === 'it runs') return ok();
      no(new Error(`Windows does not run the program for editors (${error?.code ?? 'no answer'}): ${program}`));
    });
    child.stdin.on('error', () => {});
    child.stdin.end();
  });
}

const listOf = program => join(dirname(program), `${basename(program, '.exe')}.txt`);

/**
 * What the program that is there already does, when a newer one could not be put in its place: 'reaches' when a chat that
 * it starts can be written to, 'starts' when it only starts Claude Code, null when it is gone or no chat would start.
 * Null takes it out of the editors, and a chat opened then stays out of reach, so one failure is not believed.
 */
export async function whatRuns(program) {
  if (!existsSync(program)) return null;
  const [node, js] = await readFile(listOf(program), 'utf8').then(text => text.split('\n'), () => []);
  const through = !!js && existsSync(node) && existsSync(js);      // as the launcher itself decides it
  // Without its Node the launcher starts Claude Code directly, for which the one this runs on stands in here.
  const runs = () => tryOut(program, through ? node : process.execPath).then(() => true, () => false);
  let good = await runs();
  for (const ms of PAUSES_MS) {
    if (good) break;
    await new Promise(done => { setTimeout(done, ms); });
    good = await runs();
  }
  if (!good) return null;
  return through ? 'reaches' : 'starts';
}

/** @param made where the launcher and its Node were built; given only by the tests, which build neither. */
export async function installWindowsProgram({ dir, js, sock, program, made = madeIn(ROOT) }) {
  const name = nodeIn(made), node = join(dir, name);
  if (await sizeOf(node) !== await sizeOf(join(made, name))) await replaceProgram(join(made, name), node);
  const list = listOf(program);
  await writeFile(`${list}.tmp`, `${[node, js, sock].join('\n')}\n`);
  await rename(`${list}.tmp`, list);
  await replaceProgram(join(made, LAUNCHER), program);
  await tidy(dir, name);
  await tryOut(program, node);
}
