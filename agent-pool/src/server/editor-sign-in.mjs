// Whether the Claude Code of an editor, or of a run in the background, is signed in, and the placeholder that stands in
// when it is not.
//
// The extension shows its login page, and Claude Code sends nothing, until they know a sign-in. The accounts are in the
// pool, so a made-up token is enough: the proxy asks no key of this computer and puts an account's token in its place.
// It would also hide a real sign-in, and with it the claude.ai features, so it is used only where there is none.

import { execFile } from 'node:child_process';

const PLACEHOLDER = { name: 'ANTHROPIC_AUTH_TOKEN', value: 'agent-pool' };
const FIRST_WITH_STATUS = [2, 1, 41];   // an older one would take "auth status" for a prompt
const LIMIT = 10_000;
// The list is the user's: anything can be in it.
const isPlaceholder = e => e?.name === PLACEHOLDER.name && e.value === PLACEHOLDER.value;

export const withoutPlaceholder = entries => entries.filter(e => !isPlaceholder(e));

function canTell(version) {
  const parts = String(version).split('.').map(Number);
  for (const [i, least] of FIRST_WITH_STATUS.entries()) {
    if (parts[i] !== least) return parts[i] > least;
  }
  return true;
}

/** The editor's variables on top of ours, without the credentials the app itself may have been started with. */
function environment(entries) {
  const own = Object.entries(process.env)
    .filter(([name]) => name === 'CLAUDE_CONFIG_DIR' || !/^(ANTHROPIC_|CLAUDE)/.test(name));
  const theirs = withoutPlaceholder(entries).filter(e => typeof e?.name === 'string').map(e => [e.name, String(e.value ?? '')]);
  return Object.fromEntries([...own, ...theirs]);
}

/** What a program prints. It gets nothing to read, and is given up on after a while. */
const printed = (program, args, options) => new Promise(res => {
  const limits = { timeout: LIMIT, killSignal: 'SIGKILL', windowsHide: true };
  // Signed out also ends with a failure code, so only what it printed counts.
  const child = execFile(program, args, { ...options, ...limits }, (_error, out) => res(out));
  child.stdin?.end();
});

/** Asks Claude Code itself: true, false, or null when it cannot tell. */
async function askStatus(program, options) {
  try {
    const { loggedIn } = JSON.parse(await printed(program, ['auth', 'status'], options));
    return typeof loggedIn === 'boolean' ? loggedIn : null;
  } catch {
    return null;
  }
}

/**
 * Asks the extension's own Claude Code; the placeholder does not count.
 * @param extension what findExtension() gave
 * @returns true, false, or null when it cannot tell
 */
export async function signedIn(extension, entries) {
  if (!extension?.program || !canTell(extension.version)) return null;
  return askStatus(extension.program, { env: environment(entries) });
}

/** The variables with the placeholder where it is needed. `known`: what signedIn() gave; null changes nothing. */
export function settleSignIn(known, entries) {
  if (known === null) return entries;
  const rest = withoutPlaceholder(entries);
  return known ? rest : [...rest, PLACEHOLDER];
}

/**
 * The variables a run in the background starts with, settled the same way. It is asked with all the run itself gets, in
 * the run's folder: a credential of the user's own among them, or a key helper of that project, is a real sign-in.
 */
export async function settleRun(program, { env, cwd, signal }) {
  const entries = Object.entries(env).map(([name, value]) => ({ name, value }));
  const variables = list => Object.fromEntries(list.map(e => [e.name, e.value]));
  const options = { env: variables(withoutPlaceholder(entries)), cwd, signal };
  const [version] = (await printed(program, ['--version'], options).catch(() => '')).match(/\d+(\.\d+)+/) || [];
  const known = canTell(version) ? await askStatus(program, options) : null;
  return variables(settleSignIn(known, entries));
}

/** For the list: 'ok', 'missing', 'placeholder' (stands in), 'unneeded' (hides a real sign-in), or null: unknown. */
export async function signInState(extension, entries) {
  const known = await signedIn(extension, entries);
  if (known === null) return null;
  const placed = entries.some(isPlaceholder);
  if (known) return placed ? 'unneeded' : 'ok';
  return placed ? 'placeholder' : 'missing';
}

/** What connecting did about it, for its log; null when nothing. */
export function signInNote(before, after) {
  const was = before.some(isPlaceholder), is = after.some(isPlaceholder);
  if (is) return 'Not signed in to Claude on this computer: a placeholder token lets the chat open. The proxy uses your accounts.';
  return was ? 'Signed in to Claude on this computer: removed the placeholder token.' : null;
}
