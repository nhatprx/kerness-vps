// VPS Control: how a command asks the running server. On a computer with other users, AGENT_POOL_OWN_PORT names the file
// that tells whether the port is ours: a stranger on it must not be sent the key. Then it is also 127.0.0.1 and not
// localhost, which can mean ::1, where the server does not listen but somebody else may.
const file = process.env.AGENT_POOL_OWN_PORT;
/** @type {{ isOwnPort?: (port: number) => Promise<boolean> }} */
const { isOwnPort } = file ? await import(file) : {};

/**
 * @param {number} port
 * @param {string} path
 * @param {RequestInit} [options]
 */
export async function fetchServer(port, path, options) {
  if (!isOwnPort) return fetch(`http://localhost:${port}${path}`, options);
  if (!await isOwnPort(port)) throw new Error('The proxy is not running.');
  return fetch(`http://127.0.0.1:${port}${path}`, options);
}
