// Hands out the page and the files it loads: styles, scripts, fonts and the logo. None of them need the token.
// The page itself carries the token, so it must only be reached after the Host check in http-server.mjs.

import { lstatSync, readdirSync } from 'node:fs';
import { readFile } from 'node:fs/promises';
import { extname, join, sep } from 'node:path';
import { HOSTED } from './environment.mjs';

const SCRIPT = 'text/javascript; charset=utf-8';
const TYPES = { '.css': 'text/css; charset=utf-8', '.js': SCRIPT, '.mjs': SCRIPT };
const PART = /<!-- part: ([a-z-]+\.html) -->/g;

// The font of the page, from node_modules so the app works offline. css/theme.css says which letters are in which file.
const FONTS = Object.fromEntries(['latin', 'latin-ext', 'vietnamese'].map(letters =>
  [`/fonts/questrial-${letters}.woff2`, `@fontsource/questrial/files/questrial-${letters}-400-normal.woff2`]));

const SVG_HEADERS = {
  'content-type': 'image/svg+xml',
  'content-security-policy': "default-src 'none'; style-src 'unsafe-inline'; sandbox",
  'cache-control': 'no-cache',
};

// Every style and script by the exact path it is asked for. A path that is not in this list does not exist,
// so nothing a request says is ever turned into a file name. Links are left out: they may point outside.
function listFiles(uiDir) {
  const files = new Map();
  for (const folder of ['css', 'js']) {
    for (const name of readdirSync(join(uiDir, folder), { recursive: true })) {
      const file = join(uiDir, folder, name), type = TYPES[extname(name)];
      if (type && lstatSync(file).isFile()) files.set(`/${folder}/${name.split(sep).join('/')}`, { file, type });
    }
  }
  return files;
}

function reply(res, code, headers, body) {
  res.writeHead(code, { 'x-content-type-options': 'nosniff', ...headers });
  res.end(body);
}
const missing = (res, error) =>
  reply(res, 404, { 'content-type': 'application/json; charset=utf-8', 'cache-control': 'no-store' }, JSON.stringify({ error }));

// Returns a function that answers a GET for the page or one of its files, and says whether it did.
export function createUiFiles({ root, token }) {
  const uiDir = join(root, 'src', 'ui');
  const files = listFiles(uiDir);
  // no-store: after an update, a page never runs with a script or style of the version before.
  const fresh = type => ({ 'content-type': type, 'cache-control': 'no-store', 'referrer-policy': 'no-referrer' });

  // Puts the parts from html/ where the markup names them; a part may name others.
  async function assemble(file) {
    const html = await readFile(file, 'utf8');
    const parts = new Map();
    for (const [, name] of html.matchAll(PART)) parts.set(name, await assemble(join(uiDir, 'html', name)));
    return html.replace(PART, (_, name) => parts.get(name).trimEnd());
  }
  async function page(res) {
    const html = await assemble(join(uiDir, 'index.html'));
    const { version } = JSON.parse(await readFile(join(root, 'package.json'), 'utf8'));
    const whole = html.replace('__UI_TOKEN__', token).replace('__APP_VERSION__', version);
    // VPS Control: css/hosted.css and js/base/hosted.mjs go by this.
    reply(res, 200, fresh('text/html; charset=utf-8'), HOSTED ? whole.replace('<html ', '<html data-hosted ') : whole);
  }
  async function logo(res, tint) {
    const svg = await readFile(join(root, 'assets', 'logo.svg'), 'utf8').catch(() => null);
    if (!svg) return missing(res, 'no logo');
    reply(res, 200, SVG_HEADERS, tint(svg));
  }
  async function font(res, file) {
    const body = await readFile(join(root, 'node_modules', file)).catch(() => null);
    if (!body) return missing(res, 'run npm install');
    reply(res, 200, { 'content-type': 'font/woff2', 'cache-control': 'max-age=86400' }, body);
  }
  // The source logo is black; on a dark tab strip it is white.
  const DARK_TABS = '<style>@media (prefers-color-scheme: dark) { path { fill: white } }</style>';
  const favicon = svg => svg.replace(/<svg[^>]*>/, tag => tag + DARK_TABS);

  return async function serveUiFile(req, res, path) {
    if (req.method !== 'GET') return false;
    if (path === '/' || path === '/index.html') await page(res);
    else if (path === '/favicon.svg' || path === '/favicon.ico') await logo(res, favicon);
    else if (path === '/logo.svg') await logo(res, svg => svg);
    else if (Object.hasOwn(FONTS, path)) await font(res, FONTS[path]);
    else if (files.has(path)) reply(res, 200, fresh(files.get(path).type), await readFile(files.get(path).file));
    else return false;
    return true;
  };
}
