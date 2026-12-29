// The page of a server does not show what concerns the computer in front of you.
import { after, before, test } from 'node:test';
import assert from 'node:assert/strict';
import { apiWorld } from './support/api-world.mjs';
import { hostedWorld } from './support/hosted-world.mjs';

let w, own;
before(async () => { [w, own] = await Promise.all([hostedWorld(), apiWorld()]); });
after(async () => {
  await w?.close();
  await own?.close();
});

/** The opening tags that carry this attribute. */
const tagsWith = (html, name) => [...html.matchAll(/<[a-z][^>]*>/g)].map(m => m[0]).filter(tag => new RegExp(`\\s${name}[\\s>]`).test(tag));

test('what concerns the computer in front of you is marked, and hidden on a server only', async () => {
  const { text } = await w.page('/'), here = (await own.raw({ path: '/' })).text;
  assert.match(text, /<html data-hosted lang="en">/);
  assert.match(here, /<html lang="en">/);
  const local = tagsWith(text, 'data-local').join('\n');
  for (const part of ['id="btnAwake"', 'data-k="token"', 'data-k="import"', 'id="rmSetup"', 'id="rmLogBox"', 'class="chead"']) {
    assert(local.includes(part), part);
  }
  for (const id of ['copyRun', 'copyRunCodex', 'ideList', 'claudeAppRow']) {
    const at = text.indexOf(`id="${id}"`), section = text.slice(text.lastIndexOf('<section', at), at);
    assert(at > 0 && section.startsWith('<section class="csect" data-local>'), id);
  }
  const css = (await w.page('/css/hosted.css')).text;
  assert(css.includes('[data-hosted] [data-local] { display: none !important; }'));
  assert(css.includes(':root:not([data-hosted]) [data-server] { display: none !important; }'));
  assert(text.includes('href="/css/hosted.css"'));
  assert.equal(tagsWith(text, 'data-server').length, 2);
});
