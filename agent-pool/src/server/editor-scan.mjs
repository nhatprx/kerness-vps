// Finds the editors built on VS Code that are on this computer. Each has a `product.json` that says what it is called, where
// it keeps settings and extensions, and the name of its program, so one nobody has heard of yet is found as well.

import { execFile } from 'node:child_process';
import { access, readFile, readdir, realpath } from 'node:fs/promises';
import { homedir } from 'node:os';
import { basename, delimiter, dirname, join, sep } from 'node:path';

const SPOTLIGHT_LIMIT = 4000;
const MAC = process.platform === 'darwin', WIN = process.platform === 'win32';
const exists = path => access(path).then(() => true, () => false);
const names = dir => readdir(dir).catch(() => []);
const under = async dir => (await names(dir)).map(name => join(dir, name));
const pathFolders = () => (process.env.PATH || '').split(delimiter).filter(Boolean);
/** AP_EDITOR_ROOTS: looks only in these folders. For tests, which must never find, let alone run, a real editor. */
const givenRoots = () => process.env.AP_EDITOR_ROOTS?.split(delimiter).filter(Boolean);

/** Every app Spotlight knows, wherever it is. Empty when Spotlight is off. */
const spotlight = () => new Promise(done => {
  const options = { timeout: SPOTLIGHT_LIMIT, maxBuffer: 3e7 };
  execFile('/usr/bin/mdfind', ['kMDItemContentType == "com.apple.application-bundle"'], options, (_e, out) => {
    done(String(out || '').split('\n').filter(path => path && !/\/\.Trash\/|\/Library\/Caches\/|\.app\/./.test(path)));
  });
});
/** On a disk image or another disk: comes after a copy on this one. */
const away = path => path.startsWith('/Volumes/');

async function macApps() {
  const given = givenRoots(), roots = given ?? ['/Applications', join(homedir(), 'Applications')];
  const top = (await Promise.all(roots.map(under))).flat(), isApp = path => path.endsWith('.app');
  const inner = (await Promise.all(top.filter(path => !isApp(path)).map(under))).flat();
  const all = [...top, ...inner, ...(given ? [] : await spotlight())].filter(isApp);
  const sorted = [...all.filter(path => !away(path)), ...all.filter(away)];
  return [...new Set(sorted)].map(app => ({ program: app, root: join(app, 'Contents', 'Resources', 'app') }));
}

function installFolders() {
  const home = homedir(), { LOCALAPPDATA, ProgramFiles, 'ProgramFiles(x86)': old } = process.env;
  if (WIN) return [LOCALAPPDATA && join(LOCALAPPDATA, 'Programs'), ProgramFiles, old].filter(Boolean);
  return ['/usr/share', '/usr/lib', '/opt', '/usr/local/share', '/usr/local/lib', join(home, '.local', 'share')];
}
/** Where `product.json` can be for a program in this folder. Windows can have it one deeper, in a folder named by version. */
async function layouts(program) {
  const versions = WIN ? (await names(program)).filter(name => /^[0-9a-f]{8,40}$/.test(name)) : [];
  return ['', ...versions].map(version => ({ program, root: join(program, version, 'resources', 'app') }));
}
/** The same for a folder on the PATH, which is the `bin` of the program, or of its `resources/app`. */
async function aroundBin(bin) {
  const above = dirname(bin);
  if (basename(bin) !== 'bin') return [];
  return [{ program: basename(above) === 'app' ? dirname(dirname(above)) : above, root: above }, ...await layouts(above)];
}
async function binsOnPath(known) {
  if (WIN) return pathFolders();
  const links = pathFolders().flatMap(dir => known.map(name => join(dir, name)));
  return (await Promise.all(links.map(link => realpath(link).then(dirname, () => null)))).filter(Boolean);
}
async function otherApps(known) {
  const given = givenRoots(), snaps = given || WIN ? [] : (await under('/snap')).map(dir => join(dir, 'current', 'usr', 'share'));
  const programs = (await Promise.all([...(given ?? installFolders()), ...snaps].map(under))).flat();
  const bins = await binsOnPath(known);
  // Arch Linux has the open source build without `resources/app`.
  const flat = WIN ? [] : programs.map(program => ({ program, root: program }));
  return [...await Promise.all(programs.map(layouts)), flat, ...await Promise.all(bins.map(aroundBin))].flat();
}

const isName = value => typeof value === 'string' && /^[^/\\\p{Cc}]{1,80}$/u.test(value) && !/^\.*$/.test(value);
/** What `product.json` says, or null when it is not one of an editor. Its names become paths, so one with a path in it is refused. */
async function readProduct(root) {
  try {
    const about = JSON.parse(await readFile(join(root, 'product.json'), 'utf8'));
    const { nameShort: dir, nameLong, applicationName: bin, dataFolderName, urlProtocol } = about;
    if (![dir, bin, dataFolderName, urlProtocol].every(isName)) return null;
    return { name: isName(nameLong) ? nameLong : dir, bin, dir, ext: `${dataFolderName}/extensions` };
  } catch { return null; }         // none, or unreadable
}

/** The program `bin` on the PATH, or null. */
export async function onPath(bin) {
  for (const dir of pathFolders()) {
    for (const end of WIN ? ['.cmd', '.exe', ''] : ['']) if (await exists(join(dir, bin + end))) return join(dir, bin + end);
  }
  return null;
}
/** Its command line: in its own folders, or on the PATH when that leads there. Another program can have the same name. */
async function cliOf({ program, root }, bin) {
  const file = WIN ? `${bin}.cmd` : bin;
  for (const dir of [join(root, 'bin'), join(program, 'bin')]) if (await exists(join(dir, file))) return join(dir, file);
  const other = await onPath(bin), real = other && await realpath(other).catch(() => null);
  return real?.startsWith(program + sep) ? other : null;
}

/**
 * @param known names of programs to look for on the PATH
 * @returns [{ name, bin, dir, ext, cli, program, root }]: `dir` its user-data folder, `ext` its extensions under the home folder,
 * `cli` its command line or null, `program` the folder it runs from, `root` the one with product.json. One for each `dir`.
 */
export async function scanEditors(known = []) {
  const places = await (MAC ? macApps() : otherApps(known)), found = new Map();
  const products = await Promise.all(places.map(place => readProduct(place.root)));
  for (const [i, product] of products.entries()) {
    if (!product || found.has(product.dir)) continue;
    const place = places[i], real = await realpath(place.program).catch(() => place.program);
    const cli = await cliOf({ program: real, root: place.root }, product.bin);
    found.set(product.dir, { ...product, cli, program: real + sep, root: await realpath(place.root) });
  }
  return [...found.values()];
}
