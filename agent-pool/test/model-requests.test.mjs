// The key of a device or a project is for requests to a model, and for nothing else that the accounts could do at their
// provider. Tried on both ways in: at the gateway, and at the proxy itself, which programs on the VPS reach directly.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { connect } from 'node:net';
import { notForModels } from '../engine/src/model-requests.js';
import { ACCOUNT_KEY, CODEX_UPSTREAM, engineWorld, UPSTREAM } from './support/engine-world.mjs';
import { ask, DEVICE_KEY, POOL_KEY, raw, upgradeText, WEBSOCKET } from './support/remote-world.mjs';
import { until } from './support/wait.mjs';

const PLACES = ['port', 'gateway'];
const BODY = { headers: { 'content-type': 'application/json' }, body: '{"model":"m","max_tokens":1,"messages":[]}' };

const signedIn = accessToken => ({ type: 'oauth', accessToken, refreshToken: 'made-up', expiresAt: Date.now() + 86_400_000 });
const SIGNED_IN = [{ ...signedIn('token-claude'), name: 'A' }, { ...signedIn('token-codex'), name: 'C', provider: 'codex', upstream: `http://${CODEX_UPSTREAM}` }];

const NEEDED = [
  ['POST', '/v1/messages'], ['POST', '/v1/messages?beta=true'], ['POST', '/v1/messages/count_tokens?beta=true'],
  ['GET', '/v1/models'], ['GET', '/v1/models?limit=1000'], ['GET', '/v1/models/claude-sonnet-5-5'],
  ['POST', '/backend-api/codex/responses'], ['POST', '/backend-api/codex/responses/compact'],
  ['GET', '/backend-api/codex/models?client_version=0.180.0'],
];
// With one of these the account of the owner used to go along.
const FOUND = [
  ['GET', '//api/oauth/profile'], ['GET', '/api//oauth/profile'], ['GET', '/%2fapi/oauth/profile'], ['GET', '/%2Fapi/oauth/profile'],
  ['POST', '//api/oauth/claude_cli/create_api_key'], ['GET', '//v1/code/sessions'], ['POST', '//v1/code/sessions/abc/events'],
  ['GET', '//v1/sessions'], ['GET', '/api/claude_code/user_settings'], ['GET', '/v1/files'], ['GET', '/api/organizations/x/usage'],
];
// Nothing here is a request to a model, however plainly it is written.
const OTHER = [
  ['GET', '/'], ['HEAD', '/'], ['GET', '/v1/messages'], ['DELETE', '/v1/messages'], ['OPTIONS', '/v1/messages'], ['PUT', '/v1/messages'],
  ['POST', '/v1/models'], ['HEAD', '/v1/models'], ['GET', '/v1/messages/batches'], ['POST', '/v1/messages/batches'], ['POST', '/v1/files'],
  ['GET', '/v1/organizations/me'], ['GET', '/v1/skills'], ['GET', '/v1/mcp_servers'], ['GET', '/api/oauth/profile'], ['GET', '/api/oauth/usage'],
  ['POST', '/api/oauth/claude_cli/create_api_key'], ['GET', '/v1/code/sessions'], ['POST', '/v1/sessions'], ['POST', '/v1/oauth/token'],
  ['POST', '/api/event_logging/v2/batch'], ['GET', '/v1/environments'], ['POST', '/v1/embeddings'], ['GET', '/v0/management/auth-files'],
  ['GET', '/tc-acct/A/v1/models'], ['POST', '/tc-acct/A/v1/messages'], ['GET', '/backend-api/codex/responses'], ['GET', '/backend-api/codex'],
  ['GET', '/backend-api/wham/usage'], ['GET', '/backend-api/conversations'], ['POST', '/v1/responses'], ['POST', '/V1/messages'],
  ['POST', '/v1/messagesx'], ['GET', '/v1/modelsx'], ['GET', '/v1/models/a/b'],
];
const ODD = [
  '//v1/messages', '/v1//messages', '/v1/messages/', '/v1/messages//', '/v1/messages//?beta=true', '/./v1/messages', '/v1/./messages', '/v1/messages/.',
  '/v1/messages/..', '/x/../v1/messages', '/v1/messages/../../api/oauth/profile', '/v1/messages/../files', '/backend-api/codex/../conversations',
  '/v1\\messages', '/v1/messages\\..\\files', '\\v1\\messages', '/\\v1/messages', '/v1%2fmessages', '/v1%2Fmessages', '/v1%5cmessages', '/v1/%6dessages',
  '/v1/messages/%2e%2e/files', '/v1/messages/.%2e/files', '/v1/messages/..%2ffiles', '/v1/messages/..%5cfiles', '/v1/messages/%252e%252e/files',
  '/%252fapi/oauth/profile', '/v1/messages%00', '/v1/messages%0d%0ax', '/v1/messages%', '/v1/messages%zz', '/v1/messages%3f', '/v1/messages%23',
  '/v1/messages#x', '/v1/messages?a#/../files', '/v1/messages?a=%', '/v1/messages?a=%0d%0ax', '/v1/messages?a=%00', '/v1/messages?a\\b',
  '/v1/models/..', '/v1/models/.', '/v1/models/%2e%2e', '/v1/models/..%2ffiles', '/v1/models/', '/v1/messages;x', '/v1/messages\u00e9', '/v1/messages?\u00e9',
  'http://api.anthropic.com/v1/messages', 'https://api.anthropic.com/v1/messages', 'http:/v1/messages', 'v1/messages', '*', '', '?/v1/messages',
  '//api.anthropic.com/v1/messages', '/http://api.anthropic.com/v1/messages', '/@x/v1/messages', '/:80/v1/messages',
];
// Characters that no server of Node lets through to us; the list must not count on that.
const NEVER_ARRIVE = ['/v1/messages ', '/v1/messages\t', '/v1/messages\n', '/v1/messages\0', '/v1/messages\x7f', '/v1/messages?a b'];
const TRICKS = ['x-original-url', 'x-original-uri', 'x-rewrite-url', 'x-http-method-override', 'x-http-method', 'x-method-override', 'x-override-url',
  'x-envoy-original-path', 'X-HTTP-Method-Override', 'x_original_url', 'request-uri', 'x-request-uri', 'x-url', 'x-path', 'x-host', 'destination'];
const KNOWN_HEADERS = ['host', 'x-api-key', 'anthropic-version', 'anthropic-beta', 'x-app', 'x-stainless-retry-count', 'x-claude-code-session-id',
  'x-client-request-id', 'x-codex-turn-metadata', 'x-forwarded-for', 'x-request-id', 'session-id', 'originator'];

const refused = (method, url, more) => notForModels({ method, url, headers: {}, ...more });

test('the list has what the clients need, and refuses everything else', () => {
  const headers = Object.fromEntries(KNOWN_HEADERS.map(name => [name, 'x']));
  for (const [method, url] of NEEDED) assert.equal(refused(method, url, { headers }), null, `${method} ${url}`);
  for (const [method, url] of [...FOUND, ...OTHER]) assert([400, 404].includes(refused(method, url)?.status), `${method} ${url}`);
  for (const [method, url] of OTHER) assert.equal(refused(method, url).status, 404, `${method} ${url}`);
  for (const url of [...ODD, ...NEVER_ARRIVE]) {
    for (const method of ['GET', 'POST']) assert(refused(method, url), `${method} ${JSON.stringify(url)}`);
  }
  for (const name of TRICKS) assert.equal(refused('POST', '/v1/messages', { headers: { [name]: '/v1/files' } }).status, 400, name);
  assert.equal(refused('POST', '/v1/messages', { rawHeaders: ['Host', 'a', 'host', 'b'] }).status, 400);
  assert.equal(refused('POST', '/v1/messages', { rawHeaders: ['Host', 'host', 'x', 'host'] }), null, 'a value is not a name');
});

test('an upgrade is only for the websocket of Codex', () => {
  const websocket = { upgrade: 'websocket' };
  assert.equal(notForModels({ method: 'GET', url: WEBSOCKET, headers: websocket }, true), null);
  for (const [method, url, headers] of [['GET', WEBSOCKET, { upgrade: 'h2c' }], ['GET', WEBSOCKET, {}], ['POST', WEBSOCKET, websocket], ['GET', '/v1/models', websocket],
    ['POST', '/v1/messages', websocket], ['GET', '/v1/session_ingress/ws/x', websocket], ['GET', `/${WEBSOCKET}`, websocket]]) {
    assert(notForModels({ method, url, headers }, true), `${method} ${url} ${headers.upgrade}`);
  }
  assert(notForModels({ method: 'GET', url: WEBSOCKET, headers: websocket }), 'and it is no request');
});

for (const place of PLACES) {
  test(`what is not a request to a model gets a plain answer, and nothing is sent to a provider (${place})`, async t => {
    const w = await engineWorld(t);
    const all = [...FOUND, ...OTHER, ...ODD.filter(url => url).flatMap(url => [['GET', url], ['POST', url]])];
    for (const [method, path] of all) {
      const text = `${method} ${path} HTTP/1.1\r\nhost: h\r\nx-api-key: ${DEVICE_KEY}\r\nconnection: close\r\ncontent-length: 0\r\n\r\n`;
      const { text: got, closed } = await raw(w[place], text);
      assert(closed, `${method} ${path}`);
      if (got === '') continue;                     // not even HTTP for Node
      assert.match(got, /^HTTP\/1\.1 (400|403|404) /, `${method} ${path}`);
      if (method === 'HEAD' || !got.includes('application/json')) continue;
      const { type, error } = JSON.parse(got.slice(got.indexOf('{'), got.lastIndexOf('}') + 1));
      assert(type === 'error' && error.type && error.message.startsWith('Agent Pool: '), `${method} ${path}: ${got}`);
      const up = await raw(w[place], upgradeText(path));
      assert.match(up.text, path === WEBSOCKET ? /^HTTP\/1\.1 426 / : /^(HTTP\/1\.1 (400|403|404) |$)/, `upgrade ${path}`);
    }
    assert.deepEqual([w.got, w.hosts()], [[], []]);
  });

  test(`tricks with headers and with the connection lead nowhere else (${place})`, async t => {
    const w = await engineWorld(t);
    const head = (line, ...more) => [line, 'host: h', `x-api-key: ${DEVICE_KEY}`, ...more, '', ''].join('\r\n');
    for (const name of TRICKS) {
      assert.equal((await ask(w[place], { ...BODY, headers: { ...BODY.headers, [name]: '/api/oauth/profile' } })).status, 400, name);
    }
    assert.match((await raw(w[place], head('GET /v1/models HTTP/1.1', 'host: chatgpt.com', 'connection: close'))).text, /^HTTP\/1\.1 400 /);
    for (const target of [`${UPSTREAM}:443`, 'printer.example.com:80', 'chatgpt.com:443']) {
      const basic = Buffer.from(`${DEVICE_KEY}:`).toString('base64');
      const { text } = await raw(w[place], head(`CONNECT ${target} HTTP/1.1`, `proxy-authorization: Basic ${basic}`));
      assert.match(text, /^(HTTP\/1\.1 403 |$)/, target);
    }
    for (const kind of ['h2c', 'websocket, h2c', 'x']) {
      const { text } = await raw(w[place], head(`GET ${WEBSOCKET} HTTP/1.1`, 'connection: Upgrade', `upgrade: ${kind}`));
      assert.match(text, /^HTTP\/1\.1 404 /, kind);
    }
    assert.deepEqual([w.got, w.hosts()], [[], []]);

    // Each request on a connection is judged for itself, also when all are sent at once.
    const { text } = await raw(w[place], [head('GET /v1/models HTTP/1.1'), head('GET //api/oauth/profile HTTP/1.1'), head('GET /v1/files HTTP/1.1'),
      head('GET /v1/models HTTP/1.1', 'connection: close')].join(''));
    assert.deepEqual(text.match(/HTTP\/1\.1 \d+/g), ['HTTP/1.1 200', 'HTTP/1.1 400', 'HTTP/1.1 404', 'HTTP/1.1 200']);
    // Nor does one hide behind an upgrade that was refused, or in a body.
    await raw(w[place], upgradeText(WEBSOCKET) + head('GET /v1/files HTTP/1.1', 'connection: close'));
    const hidden = head('GET /v1/files HTTP/1.1');
    await raw(w[place], head('POST /v1/messages HTTP/1.1', 'content-length: 0', 'transfer-encoding: chunked') + hidden);
    // The host of another provider moves nothing there.
    await ask(w[place], { method: 'GET', path: '/v1/models', headers: { host: 'chatgpt.com' } });
    assert.deepEqual(w.got.map(r => `${r.host}${r.url}`), Array(3).fill(`${UPSTREAM}/v1/models`));
  });

  test(`requests to a model go out as they were written, on an account (${place})`, async t => {
    const w = await engineWorld(t, { config: { accounts: SIGNED_IN } });
    for (const [method, path] of NEEDED) {
      const answer = await ask(w[place], { ...(method === 'POST' && BODY), method, path });
      assert.deepEqual([answer.status, answer.text], [200, '{"from":"upstream"}'], path);
      const { host, headers } = w.got.findLast(r => r.url === path), isCodex = path.startsWith('/backend-api/');
      assert.deepEqual([host, headers.authorization], isCodex ? [CODEX_UPSTREAM, 'Bearer token-codex'] : [UPSTREAM, 'Bearer token-claude'], path);
      assert(!JSON.stringify(headers).includes(DEVICE_KEY), path);
    }
  });

  test(`an answer in pieces arrives piece by piece (${place})`, async t => {
    const w = await engineWorld(t);
    let more;
    w.upstream.answer = (req, res) => {
      res.writeHead(200, { 'content-type': 'text/event-stream' }).write('data: {"type":"first"}\n\n');
      more = () => res.end('data: {"type":"last"}\n\n');
    };
    for (const path of ['/v1/messages?beta=true', '/backend-api/codex/responses']) {
      let got = '';
      const body = '{"model":"m","stream":true,"input":[],"messages":[]}';
      const socket = connect(w[place], '127.0.0.1', () => socket.write(
        `POST ${path} HTTP/1.1\r\nhost: h\r\nx-api-key: ${DEVICE_KEY}\r\ncontent-type: application/json\r\ncontent-length: ${body.length}\r\n\r\n${body}`));
      socket.on('data', d => { got += d; });
      await until('the first piece', () => got.includes('first'));
      assert(!got.includes('last'));
      more();
      await until('the last piece', () => got.includes('last'));
      socket.destroy();
    }
  });

  // An account cannot be put on a websocket yet, and its use could not be counted. Codex goes on over HTTP after 426.
  test(`the websocket of Codex is told to go on over HTTP (${place})`, async t => {
    const w = await engineWorld(t);
    assert.match((await raw(w[place], upgradeText(WEBSOCKET))).text, /^HTTP\/1\.1 426 Upgrade Required\r\n/);
    assert.deepEqual(w.got, []);
  });
}

test('the key of the pool, which stays on the VPS, still reaches the rest, and never with an account where the owner is meant', async t => {
  const w = await engineWorld(t), key = POOL_KEY;
  const own = 'Bearer made-up-sign-in-of-the-client';
  for (const path of ['/api/oauth/profile', '//api/oauth/profile', '/api//oauth/profile', '/%2fapi/oauth/profile', '/v1/code/sessions', '//v1/code/sessions',
    '/tc-acct/A//api/oauth/profile', '//v1/sessions']) {
    assert.equal((await ask(w.port, { path, method: 'GET', key, headers: { authorization: own } })).status, 200, path);
    const { url, headers } = w.got.at(-1);
    assert.deepEqual([url, headers.authorization], [path.replace('/tc-acct/A', ''), own], path);
    assert(!JSON.stringify(headers).includes(ACCOUNT_KEY), path);
  }
  await ask(w.port, { ...BODY, key, path: '/tc-acct/A/v1/messages' });
  assert(JSON.stringify(w.got.at(-1).headers).includes(ACCOUNT_KEY), 'keep-warm names an account like this');
  assert.equal((await ask(w.port, { path: '/teamclaude/status', method: 'GET', key })).status, 200);
});
