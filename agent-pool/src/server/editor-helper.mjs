// Puts our small extension (src/editor-helper) into the editors that start Claude Code through our program, or whose windows
// are to be loaded again, and takes it out again. An editor that runs has it at once, without loading its window again.

import { readFile, writeFile } from 'node:fs/promises';
import { homedir } from 'node:os';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { runEditor } from './editor-extension.mjs';
import { wrapperOf } from './editor-wrapper.mjs';
import { allEditors } from './editors.mjs';
import { isEnding } from './shutdown.mjs';
import { vsix } from './vsix.mjs';

const SOURCE = join(dirname(fileURLToPath(import.meta.url)), '..', 'editor-helper');
const PROGRAMS = ['extension.js', 'switch.js'];
const ID = 'agent-pool.reopen-chats';
/** It finds the window of a chat by the process that started it, which is not looked up on Windows. */
export const HAS_HELPER = process.platform !== 'win32';

/** Its entry in an editor's list, or null. Its folder stays for a while after it was taken out, so the list is read. */
async function entryIn(ide) {
  try {
    const all = JSON.parse(await readFile(join(homedir(), ide.ext, 'extensions.json'), 'utf8'));
    return all.find(e => e.identifier?.id?.toLowerCase() === ID) ?? null;
  } catch { return null; }      // no extensions at all
}
/** Where the one in an editor looks for what is asked of its windows. Null when it does not say. */
async function looksIn(ide) {
  try {
    const { relativeLocation } = await entryIn(ide);
    return JSON.parse(await readFile(join(homedir(), ide.ext, relativeLocation, 'package.json'), 'utf8')).agentPool.folder;
  } catch { return null; }      // an older one, or none
}

/** @param program the one that starts Claude Code in an editor */
export function createEditorHelper({ dataDir, program }) {
  const file = join(dataDir, 'reopen-chats.vsix'), note = join(dataDir, 'reopen-chats.json');
  const asks = join(dataDir, 'switch');            // asked of whole windows (window-switch.mjs)
  const held = new Set(), has = new Map();         // ids of editors that need it for now; id -> whether ours was put in
  let there = null, wanted = null, running = null, last = null;

  async function pack() {
    const [text, ...programs] = await Promise.all(['package.json', ...PROGRAMS].map(name => readFile(join(SOURCE, name), 'utf8')));
    const about = { ...JSON.parse(text), agentPool: { folder: asks } };
    const packed = vsix(JSON.stringify(about, null, 2), Object.fromEntries(PROGRAMS.map((name, i) => [name, programs[i]])));
    await writeFile(file, packed, { mode: 0o600 });
    return about.version;
  }
  // Editors belong to the user, not to one data folder: only what was put in from here is taken out from here.
  async function ours() {
    try { return new Set(JSON.parse(await readFile(note, 'utf8'))); } catch { return new Set(); }
  }
  async function mark(ide, on) {
    const ids = await ours();
    if (ids.has(ide.id) === on) return;
    if (on) ids.add(ide.id);
    else ids.delete(ide.id);
    await writeFile(note, JSON.stringify([...ids]), { mode: 0o600 });
  }
  async function run(ide, what, args) {
    if (!ide.cli || isEnding()) return false;
    const { ok, out } = await runEditor(ide.cli, args);
    if (!ok) console.error(`${ide.name}: the extension that opens chats again could not be ${what}. ${out}`);
    return ok;
  }
  /** Installed where it is needed. Resolves with whether it is there. */
  async function putIn(ide, now, version, isHeld) {
    const fits = now === version && (!isHeld || has.get(ide.id) || await looksIn(ide) === asks);
    const noted = (await ours()).has(ide.id);
    await mark(ide, true);                 // before: the app can quit while the editor's program goes on
    const good = fits || await run(ide, 'installed', ['--install-extension', file, '--force']);
    if (!good && !(noted && now)) await mark(ide, false);
    has.set(ide.id, good);
    return good;
  }
  /** Resolves with whether the editor has it, for chats that start through our program. */
  async function settleOne(ide, on, version, isHeld) {
    const now = (await entryIn(ide))?.version, starts = await wrapperOf(ide), ourStart = on && starts === program;
    if (ourStart || isHeld) return await putIn(ide, now, version, isHeld) && ourStart;
    if (on && starts === undefined) return !!now;            // a slip in its settings, soon put right
    if (on === null && starts === program) return false;     // not known yet whether it is wanted there
    has.delete(ide.id);
    if (!(await ours()).has(ide.id)) return false;
    const another = starts !== program && /claude-in-editor\.(sh|exe)$/.test(starts ?? '');        // another copy of the app needs it now
    if (!now || another || await run(ide, 'removed', ['--uninstall-extension', ID])) await mark(ide, false);
    return false;
  }
  /** @param on null: not known yet, so only what is held, or was, is looked at */
  async function settleAll(on) {
    const now = new Set(held), version = on || now.size ? await pack() : null;      // one held from here on has a round of its own
    let any = false;
    const those = (await allEditors()).filter(ide => on !== null || now.has(ide.id) || has.has(ide.id));
    for (const ide of those) any = await settleOne(ide, on, version, now.has(ide.id)) || any;
    return any;
  }
  async function work() {
    while (wanted) {
      const { on } = wanted;
      wanted = null;
      try {
        const any = await settleAll(on);
        if (on !== null) there = any;
      } catch (e) {
        there = false;
        console.error(`The extension for editors: ${e.message}`);
      }
    }
    running = null;
  }
  /** One at a time, the last wish counts, and never rejects: without it the user opens the chat again. */
  function settle(on) {
    if (!HAS_HELPER) return Promise.resolve();
    last = on;
    wanted = { on };
    running ??= work();
    return running;
  }
  return {
    possible: HAS_HELPER, asks, settle,
    /** Has it in an editor until release(), whatever starts Claude Code there. Resolves with whether it is. */
    async hold(ide) {
      held.add(ide.id);
      await settle(last);
      return !!has.get(ide.id);
    },
    release(ide) {
      held.delete(ide.id);
      return settle(last);
    },
    /** Whether any editor has it. Null until that is known. */
    ready: () => there,
  };
}
