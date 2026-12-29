// Files between the user and an agent: those an answer names, which the user gets by tapping a button, and the pictures
// the user sends.

import { statSync } from 'node:fs';
import { readFile } from 'node:fs/promises';
import { homedir } from 'node:os';
import { basename, isAbsolute, join, parse, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { HOSTED } from './environment.mjs';
import { keyOf } from './telegram-text.mjs';

const PHOTO = /\.(png|jpe?g|webp)$/i, DOCUMENT = /\.(png|jpe?g|webp|gif|svg|pdf|docx?|xlsx?|pptx?|csv|md|txt|html?|zip|mp[34]|mov|wav)$/i;
const IMAGE = /^image\/(png|jpeg|gif|webp)$/, MAX_IMAGE = 3_700_000;   // the API takes 5 MB, as base64
const TOO_LARGE = 'This picture is too large. Send it as a photo, not as a file.';

function sendable(file) {
  try {
    const s = statSync(file);
    return s.isFile() && s.size > 0 && s.size <= 50e6;
  } catch { return false; }        // not there
}
/** The path a name in an answer stands for, or null when it is an address of something else. */
function pathOf(name) {
  const n = name.trim().replace(/#.*$/, '').replace(/:\d+(-\d+)?$/, '');
  if (/^file:\/\//i.test(n)) {
    try { return fileURLToPath(n); } catch { return n.slice(7).replace(/^\/(?=[a-z]:)/i, ''); }
  }
  if (/^[a-z][a-z+.-]+:/i.test(n)) return null;
  try { return decodeURIComponent(n); } catch { return n; }
}
/**
 * Whether only looking at a file would make Windows sign in to another computer, whose name anybody can have put into an
 * answer. The share the chat itself works on is fine.
 */
const isElsewhere = (file, folder) => /^[\\/]{2}/.test(file) && process.platform === 'win32'
  && parse(file).root.toLowerCase() !== parse(resolve(folder || '.')).root.toLowerCase();
// Windows takes / and \, and names in capitals or not, for the same file.
const keyOfPath = file => process.platform === 'win32' ? file.toLowerCase() : file;

/** The documents and pictures an answer names that are on this computer: at most three. Source code is not offered. */
export function filesIn(md, folder) {
  if (HOSTED) return [];           // VPS Control: they are on the device of the agent, and the files here are nobody's business
  const names = [...md.matchAll(/\]\(<?((?:[^()\n<>]|\([^()\n]*\))+)>?\)|`([^`\n]+)`/g)].map(m => m[1] ?? m[2]), out = new Map();
  for (const name of names) {
    let n = pathOf(name);
    if (n?.startsWith('~/')) n = join(homedir(), n.slice(2));
    if (!n || !DOCUMENT.test(n) || (!isAbsolute(n) && !folder)) continue;
    const file = isAbsolute(n) ? resolve(n) : resolve(folder, n), key = keyOfPath(file);
    if (!out.has(key) && !isElsewhere(file, folder) && sendable(file)) out.set(key, file);
  }
  return [...out.values()].slice(0, 3);
}

export function createFiles({ link, out }) {
  const offered = new Map();      // key -> { file, chat }
  function offer(file, chat) {
    const k = keyOf(`${chat}|${file}`);
    offered.delete(k);
    offered.set(k, { file, chat });
    if (offered.size > 200) offered.delete(offered.keys().next().value);
    return k;
  }
  async function send({ file, chat }) {
    const data = await readFile(file), name = basename(file), photo = PHOTO.test(name) && data.length < 10e6;
    const as = kind => out.upload(kind, new Blob([data]), name, { timeout: 120_000, chat });
    // Telegram refuses pictures of odd sizes as photos, and takes them as files.
    const asPhoto = () => as('photo').catch(e => {
      if (e.code !== 400) throw e;
      return as('document');
    });
    out.remember(await (photo ? asPhoto() : as('document')), chat);
  }
  function notSent(e, { file, chat }) {
    const why = e.code === 'ENOENT' ? 'it is no longer there.' : e.code?.toFixed ? e.message : 'it could not be read.';
    out.push(`${basename(file).replace(/[*`]/g, '')} was not sent: ${why}`, {}, chat);
  }

  async function fetched(path) {
    try {
      const r = await fetch(link.fileUrl(path), { signal: AbortSignal.timeout(30_000) });
      if (r.ok) return Buffer.from(await r.arrayBuffer());
    } catch { /* said below: the cause can hold the token */ }
    throw new Error('The picture could not be fetched from Telegram. Send it again.');
  }
  /** The picture of a message: what the agent gets, or why it does not. */
  async function picture(m) {
    const d = m.document;
    if (d && !IMAGE.test(d.mime_type || '')) throw new Error('Only text and pictures (PNG, JPEG, GIF, WebP) can be sent to an agent.');
    const f = d || m.photo.filter(p => !p.file_size || p.file_size <= MAX_IMAGE).at(-1);
    if (!f || f.file_size > MAX_IMAGE) throw new Error(TOO_LARGE);
    const { file_path: path } = await link.call('getFile', { file_id: f.file_id });
    const data = await fetched(path);
    if (data.length > MAX_IMAGE) throw new Error(TOO_LARGE);
    return { type: d ? d.mime_type : 'image/jpeg', data: data.toString('base64') };
  }

  return {
    picture,
    /** A button for each file on this computer that an answer names. */
    buttons: (text, folder, chat) => filesIn(text, folder)
      .map(f => [{ text: `Get ${basename(f)}`.slice(0, 60), callback_data: `h:${offer(f, chat)}` }]),
    /** @returns what to say to the tap on such a button */
    get(key) {
      const f = offered.get(key);
      if (!f) return 'This button is too old. Ask the agent for the file again.';
      send(f).catch(e => notSent(e, f));
      return 'Sending…';
    },
  };
}
