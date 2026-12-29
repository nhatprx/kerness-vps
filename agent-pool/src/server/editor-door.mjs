// Where the programs in the editors (route-wrapper.mjs) find the app. Whoever could take that place could make Claude
// Code act.
//
// On macOS and Linux it is a socket file that only this user can open; it cannot be taken over while the app is off.
// Windows has named pipes: only this user can write to ours, but anybody could make one under a name that is free. So
// the name is new at each start, and a file that only this user can read says it, with a key. The program there does
// nothing until the app has proved that it has the key.

import { createHmac, randomBytes, randomUUID } from 'node:crypto';
import { mkdir, rename, rm, writeFile } from 'node:fs/promises';
import { dirname } from 'node:path';

const WIN = process.platform === 'win32';
/** The name of what the programs are given: the socket, or the file about the pipe. */
export const DOOR = WIN ? 'route.json' : 'route.sock';

const listening = (server, path) => new Promise((ok, no) => {
  server.once('error', no);
  server.listen(path, ok);
});

async function openSocket(server, file) {
  if (Buffer.byteLength(file) > 100) throw new Error('The data folder has too long a path for messages into open chats.');
  await rm(file, { force: true });
  const was = process.umask(0o177);
  try { await listening(server, file); } finally { process.umask(was); }
}

/** @param file the path the programs are given. One that ends in .json tells of a pipe */
export function createDoor(file) {
  const key = randomBytes(32).toString('hex');
  async function openPipe(server) {
    const name = `agent-pool-${randomUUID()}`, path = WIN ? `\\\\.\\pipe\\${name}` : file.replace(/json$/, 'sock');
    await listening(server, path);
    await writeFile(`${file}.tmp`, JSON.stringify({ path, key }), { mode: 0o600 });
    await rename(`${file}.tmp`, file);
  }
  return {
    async open(server) {
      await mkdir(dirname(file), { recursive: true });
      await (file.endsWith('.json') ? openPipe : openSocket)(server, file);
    },
    /** Shows that we have the key, without telling it: everybody may read from a pipe. */
    prove: nonce => createHmac('sha256', key).update(`app ${nonce}`).digest('hex'),
  };
}
