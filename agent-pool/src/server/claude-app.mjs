// The Claude desktop app through Agent Pool: its own mode for gateways ("third-party inference").
//
// In that mode the app keeps everything in a folder of its own, Claude-3p, asks for no sign-in, and sends what it asks
// of a model to the address configured there. The folder of its claude.ai mode is never touched. The app reads these
// files when it starts, so the user has to quit and reopen it.

import { existsSync } from 'node:fs';
import { chmod, lstat, mkdir, readFile, realpath, rename, rm, writeFile } from 'node:fs/promises';
import { homedir, platform } from 'node:os';
import { join } from 'node:path';
import { lacksFeatures, NAMES, withFeatures } from './claude-app-features.mjs';

const ENTRY = { id: 'a9e47b00-1c5d-4f0e-9b1a-3466c1a0de00', name: 'Agent Pool' };
const MODE = 'deploymentMode', DEV = 'allowDevTools';
const MANAGED = {
  darwin: ['/Library/Managed Preferences/com.anthropic.claudefordesktop.plist'],
  linux: ['/etc/claude-desktop/managed-settings.json'],
};
const IS_MANAGED = 'Your organization manages the Claude app on this computer, so it cannot be connected here.';
// The proxy asks no key of this computer, but the app wants one.
const connection = port => ({
  inferenceProvider: 'gateway', inferenceCredentialKind: 'static', inferenceGatewayAuthScheme: 'bearer',
  inferenceGatewayBaseUrl: `http://localhost:${port}`, inferenceGatewayApiKey: 'agent-pool',
});

/** `own`: the folder of the claude.ai mode, which shows that the app was used here. `dir`: the one for gateways. */
function folders() {
  const home = homedir();
  if (platform() === 'darwin') {
    const base = join(home, 'Library', 'Application Support');
    return { own: join(base, 'Claude'), dir: join(base, 'Claude-3p') };
  }
  if (platform() === 'win32') {
    const data = join(home, 'AppData');
    return {
      own: join(process.env.APPDATA || join(data, 'Roaming'), 'Claude'),
      dir: join(process.env.LOCALAPPDATA || join(data, 'Local'), 'Claude-3p'),
    };
  }
  const base = process.env.XDG_CONFIG_HOME || join(home, '.config');
  return { own: join(base, 'Claude'), dir: join(base, 'Claude-3p') };
}
function paths() {
  const { own, dir } = folders(), library = join(dir, 'configLibrary');
  return {
    own, dir, library, meta: join(library, '_meta.json'), app: join(dir, 'claude_desktop_config.json'),
    developer: join(dir, 'developer_settings.json'), entry: id => join(library, `${id}.json`),
  };
}

/** The object in a file; {} without one. Anything else is an error, so that it is never written over. */
async function readObject(file) {
  let text;
  try {
    text = await readFile(file, 'utf8');
  } catch (e) {
    if (e.code === 'ENOENT') return {};
    throw e;
  }
  let value = null;
  try { value = JSON.parse(text.replace(/^\uFEFF/, '')); } catch { /* said below */ }
  if (!value || typeof value !== 'object' || Array.isArray(value)) throw new Error(`${file} could not be read. Fix or delete it first.`);
  return value;
}
async function write(path, value) {
  // A link stays: the file it points to is the one that changes.
  const file = await realpath(path).catch(e => {
    if (e.code === 'ENOENT') return path;
    throw e;
  });
  const tmp = `${file}.agent-pool-${process.pid}.tmp`;
  await writeFile(tmp, `${JSON.stringify(value, null, 2)}\n`, { mode: 0o600 });
  await rename(tmp, file);
}
/** Sets one member, or removes it when `value` is undefined; without any left the file goes too, unless it is a link. */
async function writeMember(file, object, name, value) {
  const { [name]: _, ...rest } = object;
  const next = value === undefined ? rest : { ...rest, [name]: value };
  const link = await lstat(file).then(s => s.isSymbolicLink(), () => false);
  if (link || Object.keys(next).length) await write(file, next);
  else await rm(file, { force: true });
}

const entriesOf = meta => (Array.isArray(meta.entries) ? meta.entries.filter(Boolean) : []);
async function readAll(p) {
  const meta = await readObject(p.meta);
  return { meta, app: await readObject(p.app), developer: await readObject(p.developer) };
}

/** What disconnecting puts back. Connecting again must not take ours for the user's, nor miss what they chose since. */
function whatWasThere(before, known, { meta, app, developer }) {
  const ours = meta.appliedId === ENTRY.id;
  // Without another configuration in use, the mode for gateways is the one we set.
  const ourMode = app[MODE] === '3p' && (ours || (known && !meta.appliedId));
  return {
    appliedId: ours ? before.appliedId : meta.appliedId,
    mode: ourMode ? before.mode : app[MODE],
    developer: known ? before.developer : developer[DEV],
  };
}

const APP_FOLDERS = ['/Applications', join(homedir(), 'Applications')];
/** @param managedFiles where an organization's settings are; @param appFolders where the app is, on macOS */
export function createClaudeApp({ dataDir, port: getPort, managedFiles = MANAGED[platform()] || [], appFolders = APP_FOLDERS }) {
  const stateFile = join(dataDir, 'claude-app-state.json');
  let queue = Promise.resolve();
  const oneAtATime = work => {
    const run = queue.then(work);
    queue = run.catch(() => {});
    return run;
  };
  const installed = p => existsSync(p.own) || existsSync(p.dir)
    || (platform() === 'darwin' && appFolders.some(root => existsSync(join(root, 'Claude.app'))));

  async function stateOf(p, port) {
    const { meta, app } = await readAll(p);
    if (typeof meta.appliedId !== 'string' || !meta.appliedId || app[MODE] === '1p') return { state: 'none' };
    const applied = await readObject(p.entry(meta.appliedId));
    if (!applied.inferenceProvider) return { state: 'none' };
    const same = meta.appliedId === ENTRY.id && applied.inferenceGatewayBaseUrl === connection(port).inferenceGatewayBaseUrl;
    if (!same) return { state: 'other' };
    return { state: 'connected', outdated: lacksFeatures(applied, (await readObject(stateFile)).offered || []) };
  }
  /** @returns { installed, state: 'none' | 'connected' | 'other', outdated, managed, error }; `outdated`: connect again for what is new */
  async function status() {
    const p = paths(), managed = managedFiles.some(existsSync);
    const known = { installed: installed(p), state: 'none', outdated: false, managed, error: null };
    if (!known.installed) return known;
    try {
      return { ...known, ...(await stateOf(p, await getPort())) };
    } catch (e) {
      return { ...known, error: e.message };
    }
  }

  async function connect() {
    const p = paths(), port = await getPort();
    if (!port) throw new Error('No proxy port in the config.');
    if (!installed(p)) throw new Error('The Claude app was not found on this computer.');
    const { meta, app, developer } = await readAll(p);
    if (meta.hybridPointer || managedFiles.some(existsSync)) throw new Error(IS_MANAGED);
    const before = await readObject(stateFile), entry = await readObject(p.entry(ENTRY.id));
    // Pointed at another gateway since then: nothing of that one is kept, so everything is offered anew.
    const ours = [port, before.port].some(at => at && entry.inferenceGatewayBaseUrl === connection(at).inferenceGatewayBaseUrl);
    const offered = ours ? before.offered || [] : [];
    const back = whatWasThere(before, existsSync(stateFile), { meta, app, developer });
    await write(stateFile, { ...back, port: before.port, offered });
    await mkdir(p.library, { recursive: true, mode: 0o700 });
    await chmod(p.library, 0o700);
    await write(p.entry(ENTRY.id), withFeatures(ours ? entry : {}, connection(port), offered));
    await write(stateFile, { ...back, port, offered: NAMES });
    await writeMember(p.developer, developer, DEV, true);
    await write(p.meta, { ...meta, appliedId: ENTRY.id, entries: [...entriesOf(meta).filter(e => e.id !== ENTRY.id), ENTRY] });
    await writeMember(p.app, app, MODE, '3p');      // last: this is what switches the app over
    return { ok: true };
  }

  async function disconnect() {
    const p = paths(), before = await readObject(stateFile);
    const { meta, app, developer } = await readAll(p);
    // A mode chosen in the app since then stays.
    if (app[MODE] === '3p') await writeMember(p.app, app, MODE, before.mode);
    const entries = entriesOf(meta).filter(e => e.id !== ENTRY.id);
    if (entriesOf(meta).length || meta.appliedId) {
      const back = entries.some(e => e.id === before.appliedId) ? before.appliedId : '';
      await write(p.meta, { ...meta, appliedId: meta.appliedId === ENTRY.id ? back : meta.appliedId, entries });
    }
    await rm(p.entry(ENTRY.id), { force: true });
    if (existsSync(stateFile) && developer[DEV] === true) await writeMember(p.developer, developer, DEV, before.developer);
    await rm(stateFile, { force: true });
    return { ok: true };
  }

  return { status, connect: () => oneAtATime(connect), disconnect: () => oneAtATime(disconnect) };
}
