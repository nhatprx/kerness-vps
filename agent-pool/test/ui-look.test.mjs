// The look of the page: colours, text sizes and corners come from theme.css alone, and what is written can be read.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { existsSync, readdirSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import { ROOT } from './support/app-server.mjs';

const UI = join(ROOT, 'src', 'ui'), read = file => readFileSync(join(UI, file), 'utf8');
const theme = read('css/theme.css');
const files = readdirSync(UI, { recursive: true }).filter(f => /\.(css|mjs|js|html)$/.test(f) && !f.endsWith('theme.css'));
const [darkCss, lightCss] = theme.slice(theme.indexOf(':root {')).split('html[data-theme="light"]');
const tokens = css => Object.fromEntries([...css.matchAll(/^ {2}(--[\w-]+): ([^;]+);/gm)].map(m => [m[1], m[2]]));
const dark = tokens(darkCss), light = { ...dark, ...tokens(lightCss) };

test('no colour, text size, corner or font is written outside theme.css', () => {
  const colour = /#[0-9a-f]{3,8}\b(?![\w-])|\b(?:rgba?|hsla?|oklch|oklab|color-mix)\(|:\s*(?:white|black|red|green|blue|gray|grey)\b/i;
  const size = /font(?:-size)?:[^;]*\d(?:px|rem|em)\b|border-radius:\s*[1-9]/;
  for (const file of files) {
    read(file).split('\n').forEach((line, i) => {
      const own = line.replace(/href="#[^"]*"|['"`(]#\w+|<path.*/g, '').replace(/&#\d+;/g, '');
      assert.doesNotMatch(own, colour, `${file}:${i + 1}`);
      if (file.endsWith('.css')) assert.doesNotMatch(own.replace(/\/1\.\d+|\/\d+px/, ''), size, `${file}:${i + 1}`);
    });
  }
});

test('the short message is at the bottom, away from the switches at the top whose change it tells', () => {
  const [, rule] = read('css/dialogs.css').match(/^\.toast \{([^}]+)\}/m);
  assert.match(rule, /\n {2}bottom: \d+px;/);
  assert.doesNotMatch(rule, /\n {2}top:/);
});

test('every token used exists, every token is used, and light replaces only what dark has', () => {
  const css = files.filter(f => f.endsWith('.css')).map(read).join('\n');
  const used = new Set([...(css + theme).matchAll(/var\((--[\w-]+)/g)].map(m => m[1]));
  const local = new Set([...css.matchAll(/^\s*(--[\w-]+):/gm)].map(m => m[1]));
  for (const name of used) assert(name in dark || local.has(name), `${name} is not in theme.css`);
  for (const name of Object.keys(dark)) assert(used.has(name), `${name} is not used`);
  for (const name of Object.keys(tokens(lightCss))) assert(name in dark, `${name} is only in light`);
});

test('every font named in theme.css is there, and every Vietnamese letter has a file', () => {
  const faces = [...theme.matchAll(/questrial-([\w-]+)\.woff2[\s\S]*?unicode-range: ([^;]+);/g)];
  assert.equal(faces.length, 3);
  const ranges = faces.flatMap(([, letters, range]) => {
    assert(existsSync(join(ROOT, `node_modules/@fontsource/questrial/files/questrial-${letters}-400-normal.woff2`)), letters);
    return range.split(',').map(r => r.trim().slice(2).split('-').map(n => parseInt(n, 16)));
  });
  const tones = ['', '\u0300', '\u0301', '\u0303', '\u0309', '\u0323'];
  const vowels = [...'aăâeêioôơuưy'].flatMap(v => tones.map(tone => (v + tone).normalize('NFC')));
  for (const letter of [...vowels, ...vowels.map(v => v.toUpperCase()), 'đ', 'Đ', '₫']) {
    assert.equal(letter.length, 1);
    const code = letter.codePointAt(0);
    assert(ranges.some(([from, to = from]) => code >= from && code <= to), letter);
  }
});

function parse(value) {
  if (value.startsWith('#')) {
    const hex = value.length === 4 ? [...value.slice(1)].map(c => c + c) : value.slice(1).match(/../g);
    return [...hex.map(x => parseInt(x, 16)), 1];
  }
  return value.match(/[\d.]+/g).map(Number);
}
// Paints one colour over another, from the page upwards.
const paint = (layers, all) => layers.map(name => parse(all[`--color-${name}`])).reduce((below, [r, g, b, a]) =>
  [r, g, b].map((c, i) => c * a + below[i] * (1 - a)), [0, 0, 0]);
function luminance(rgb) {
  const [r, g, b] = rgb.map(c => c / 255).map(c => (c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4));
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
}
function contrast(ground, front, all) {
  const [a, b] = [paint(ground, all), paint([...ground, front], all)].map(luminance).sort((x, y) => y - x);
  return (a + 0.05) / (b + 0.05);
}

// What lies on what in the page. `text` needs 4.5:1, `mark` 3:1.
const PLAIN = [['page'], ['panel'], ['raised']], ROW = [['page', 'hover'], ['panel', 'hover'], ['page', 'selected']];
const FIELD = PLAIN.map(g => [...g, 'control']), TAG = PLAIN.map(g => [...g, 'neutral-soft']);
const PAIRS = [
  ['text', [...PLAIN, ...ROW, ...FIELD, ...TAG, ['overlay'], ['track'], ['page', 'control', 'control-hover']]],
  ['text-secondary', [...PLAIN, ...ROW, ...FIELD, ...TAG, ['overlay'], ['track'], ['page', 'warning-soft']]],
  ['text-muted', [...PLAIN, ...ROW, ...FIELD, ...TAG, ['track']]],
  ['on-brand', [['brand'], ['brand-hover']]], ['on-danger', [['danger-fill'], ['danger-fill-hover']]],
  ...['info', 'success', 'warning', 'danger'].map(tone => [tone, PLAIN.map(g => [...g, `${tone}-soft`])]),
  ['warning', PLAIN], ['danger', [...PLAIN, ...FIELD, ['page', 'control-hover']]],
];
const MARKS = [
  ['field-line', [...PLAIN, ...FIELD]], ['field-line-hover', FIELD], ['focus', [...PLAIN, ['track']]], ['brand', PLAIN],
  ['text-muted', [...PLAIN, ['track'], ['panel', 'control-hover']]],
  ['success-mark', [['page'], ['panel'], ['track']]], ['warning-mark', [['page'], ['panel'], ['track']]],
  ['danger-mark', [...PLAIN]], ['series-1', [['panel']]],
];
for (const [name, all] of Object.entries({ dark, light })) {
  test(`${name}: text has a contrast of 4.5 to 1, marks 3 to 1`, t => {
    for (const [pairs, least] of [[PAIRS, 4.5], [MARKS, 3]]) {
      const found = pairs.flatMap(([front, grounds]) => grounds.map(g => [contrast(g, front, all), `${front} on ${g.join(' + ')}`]));
      found.sort((a, b) => a[0] - b[0]);
      t.diagnostic(`closest to ${least}: ${found.slice(0, 4).map(([n, what]) => `${n.toFixed(2)} ${what}`).join('; ')}`);
      assert(found[0][0] >= least, found[0].join(' '));
    }
  });
}
