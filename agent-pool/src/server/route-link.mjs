// The way from the program in an editor (route-wrapper.mjs) to the app: finding it, making sure on Windows that it is the
// app, and trying again when it is not there. Copied to the data folder with it: node built-ins only.
import { createHmac, randomUUID } from 'node:crypto';
import { readFileSync } from 'node:fs';
import { connect } from 'node:net';

const PROOF_MS = 2000, AGAIN_MS = 3000;

/** Where the app is. On Windows a file says it (see editor-door.mjs), null while there is none. */
function door(sock) {
  if (!sock.endsWith('.json')) return { path: sock };
  try {
    const { path, key } = JSON.parse(readFileSync(sock, 'utf8'));
    return path && key ? { path, key } : null;
  } catch { return null; }
}

/**
 * Connects, over and over.
 * @param greet (link): it is the app, and can be written to @param hear (message): what the app says
 * @param gone (): the link is over @param never (): the first try did not get there, or ended
 */
export function dial({ sock, greet, hear, gone, never }) {
  const at = door(sock), s = at && connect(at.path), nonce = randomUUID();
  let known = false, buf = '';
  const over = () => {
    if (known) gone();
    never?.();
    setTimeout(dial, AGAIN_MS, { sock, greet, hear, gone }).unref();
  };
  if (!s) return over();
  const begin = () => {
    known = true;
    greet(s);
  };
  /** Somebody else can have made a pipe with that name: only one that has the key is listened to. */
  function prove() {
    s.write(JSON.stringify({ prove: nonce }) + '\n');
    setTimeout(() => { if (!known) s.destroy(); }, PROOF_MS).unref();
  }
  function take(m) {
    if (known) return hear(m);
    if (m.proof === createHmac('sha256', at.key).update(`app ${nonce}`).digest('hex')) begin();
    else s.destroy();
  }
  s.setEncoding('utf8');
  s.on('connect', () => (at.key ? prove() : begin()));
  s.on('data', d => {
    const ls = (buf + d).split('\n');
    buf = ls.pop();
    for (const l of ls) try { take(JSON.parse(l)); } catch { /* not for us */ }
  });
  s.on('error', () => {});
  s.on('close', over);
}
