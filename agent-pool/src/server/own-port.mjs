// VPS Control: whether a port of this computer is held by the user this runs as. On a server any other user can take the
// port of the proxy while the proxy is not there, and would be sent the keys. The engine loads this file too
// (engine/src/own-server.js), so it imports only what Node has built in.

import { readFile } from 'node:fs/promises';

const LISTENS = '0A';

/** @param table what Linux says about its TCP sockets: one line each, with the addresses in hexadecimal */
export function listensAs(uid, port, table) {
  const place = `0100007F:${port.toString(16).toUpperCase().padStart(4, '0')}`;       // 127.0.0.1
  return table.split('\n').some(line => {
    const [, address, , state, , , , owner] = line.trim().split(/\s+/);
    return address === place && state === LISTENS && Number(owner) === uid;
  });
}

/** Asked anew before each use, as the proxy can end at any moment. False where it cannot be known. */
export async function isOwnPort(port) {
  try {
    return listensAs(process.getuid(), port, await readFile('/proc/self/net/tcp', 'utf8'));
  } catch { return false; }
}
