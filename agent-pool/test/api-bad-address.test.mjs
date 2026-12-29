// Addresses that cannot be parsed, and other odd ones: each gets an answer, and the app goes on.
import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import { apiWorld, brief } from './support/api-world.mjs';
import { raw } from './support/remote-world.mjs';

const UNREADABLE = ['//', '///', '//?token=x', '//:99999/', '//[', 'http://', 'http://[', 'http://a:99999/', '/\\'];
const ODD = ['//example.com/api/rules', '/%', '/%zz', '/..//', '*', '/__proto__', '/fonts/__proto__', `/${'a'.repeat(9000)}`];
let w;

before(async () => { w = await apiWorld(); });
after(() => w?.close());

const port = () => new URL(w.url).port;
// Written by hand: the HTTP client refuses some of these.
const ask = async (path, { method = 'GET', host = `127.0.0.1:${port()}`, extra = [] } = {}) => {
  const { text } = await raw(port(), [`${method} ${path} HTTP/1.1`, `host: ${host}`, 'connection: close', ...extra, '', ''].join('\r\n'));
  return { status: Number(text.split(' ')[1]), body: text.split('\r\n\r\n')[1] };
};
const goesOn = async what => assert.equal(brief(await w.raw({ path: '/api/rules' })).status, 200, `the app is gone after ${what}`);

test('an address that cannot be parsed gets 400, with or without the token, and the app goes on', async () => {
  for (const path of UNREADABLE) {
    for (const options of [{}, { method: 'POST' }, { extra: [`x-ui-token: ${w.token}`] }]) {
      const { status, body } = await ask(path, options);
      assert.equal(status, 400, path);
      assert.match(body, /\{"error":"This address cannot be read\."\}/, path);
    }
    await goesOn(path);
  }
});

test('the Host is still checked first', async () => {
  for (const path of UNREADABLE) assert.equal((await ask(path, { host: 'example.com' })).status, 403, path);
});

test('other odd addresses are not found, and the app goes on', async () => {
  for (const path of ODD) {
    const { status } = await ask(path);
    assert([401, 404].includes(status), `${path.slice(0, 40)}: ${status}`);
    await goesOn(path.slice(0, 40));
  }
});
