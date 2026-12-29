// Throwaway folders, free ports and the processes a test starts: all gone when the test file ends, also after a failure.
import { mkdtempSync, realpathSync, rmSync } from 'node:fs';
import { createServer } from 'node:net';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

const children = new Set(), folders = new Set();

function removeAll() {
  for (const child of children) child.kill();
  for (const dir of folders) {
    try {
      rmSync(dir, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 });
    } catch (e) {
      console.error(`left behind: ${dir} (${e.message})`);
    }
  }
}
process.on('exit', removeAll);
for (const signal of ['SIGINT', 'SIGTERM']) process.on(signal, () => process.exit(1));

export function throwawayFolder() {
  // Resolved, because macOS reaches its temp folder through a link and Claude Code records the real path.
  const dir = realpathSync(mkdtempSync(join(tmpdir(), 'ap-')));
  folders.add(dir);
  return dir;
}

/** Kills `child` with the test file if it is still running then. */
export function track(child) {
  children.add(child);
  child.on('exit', () => children.delete(child));
  return child;
}

export const exited = child => child.exitCode != null || child.signalCode != null;

/** Ends a child and waits for it; SIGKILL when it does not go. */
export async function stop(child, ask = c => c.kill()) {
  if (exited(child)) return;
  const closed = new Promise(r => child.once('exit', r));
  const force = setTimeout(() => child.kill('SIGKILL'), 8000);
  ask(child);
  await closed;
  clearTimeout(force);
}

export const freePort = () => new Promise(resolve => {
  const server = createServer().listen(0, '127.0.0.1', () => {
    const { port } = server.address();
    server.close(() => resolve(port));
  });
});

/** Listens on a free port of this computer. */
export async function listen(server) {
  await new Promise(r => server.listen(0, '127.0.0.1', r));
  const { port } = server.address();
  const close = () => {
    server.closeAllConnections();
    server.close();
  };
  return { port, url: `http://127.0.0.1:${port}`, close };
}

/** Ends what a test left running, so that its file can end. */
export const stopAll = () => Promise.all([...children].map(child => stop(child)));
