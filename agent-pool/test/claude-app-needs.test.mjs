// What the Claude app asks of a gateway for Auto mode, web search and the long context: the proxy passes it on unchanged.
// The list: https://claude.com/docs/third-party/claude-desktop/gateway-auto-mode.md
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { engineWorld } from './support/engine-world.mjs';
import { ask } from './support/remote-world.mjs';

const BETA = 'dangerous-tool-use-2026-09-03';
const VERSION = { 'anthropic-version': '2023-06-01' };
const REQUEST = {
  model: 'claude-sonnet-5', max_tokens: 9, messages: [{ role: 'user', content: 'hi' }],
  safeguards: { made_up: { folder: '/made/up', unknown_key: [1, null] } },
  tools: [{ type: 'web_search_20250305', name: 'web_search', max_uses: 3 }],
};
const VERDICT = { toolu_made_up: { verdict: 'allow', unknown_key: 1 } };
const USE = { type: 'tool_use', id: 'toolu_made_up', name: 'Bash', input: {} };
const USAGE = { input_tokens: 1, output_tokens: 1 };
const MESSAGE = { id: 'msg_1', type: 'message', role: 'assistant', model: 'claude-sonnet-5', usage: USAGE };
const event = data => `event: ${data.type}\ndata: ${JSON.stringify(data)}\n\n`;
const EVENTS = [
  { type: 'message_start', message: { ...MESSAGE, content: [] } },
  { type: 'content_block_start', index: 0, content_block: USE },
  { type: 'content_block_stop', index: 0 },
  { type: 'message_delta', delta: { stop_reason: 'tool_use', safeguard_results: VERDICT }, usage: USAGE },
  { type: 'message_stop' },
].map(event).join('');

/** Answers every request like `reply` says, and keeps what arrived. */
function answering(w, type, reply) {
  const got = [];
  w.upstream.answer = async (req, res) => {
    let body = '';
    for await (const part of req) body += part;
    got.push({ beta: req.headers['anthropic-beta'], body: body && JSON.parse(body) });
    res.writeHead(200, { 'content-type': type }).end(reply);
  };
  return got;
}

test('a request keeps the check of Auto mode and the web search, and the answer its verdicts', async t => {
  const w = await engineWorld(t), headers = { ...VERSION, 'content-type': 'application/json', 'anthropic-beta': BETA };
  const whole = JSON.stringify({ ...MESSAGE, content: [USE], stop_reason: 'tool_use', safeguard_results: VERDICT });
  for (const [stream, type, reply] of [[false, 'application/json', whole], [true, 'text/event-stream', EVENTS]]) {
    const got = answering(w, type, reply);
    const answer = await ask(w.port, { headers, body: JSON.stringify({ ...REQUEST, stream }) });
    assert.deepEqual([answer.status, answer.text], [200, reply], `stream ${stream}`);
    assert.equal(got.length, 1);
    assert(got[0].beta.split(',').includes(BETA));
    assert.deepEqual([got[0].body.safeguards, got[0].body.tools], [REQUEST.safeguards, REQUEST.tools]);
  }
});

test('the list of models says how much context each has', async t => {
  const w = await engineWorld(t), models = { data: [{ type: 'model', id: 'claude-sonnet-5', max_input_tokens: 1_000_000 }], has_more: false };
  answering(w, 'application/json', JSON.stringify(models));
  const answer = await ask(w.port, { method: 'GET', path: '/v1/models', headers: VERSION });
  assert.deepEqual([answer.status, JSON.parse(answer.text).data], [200, models.data]);
});
