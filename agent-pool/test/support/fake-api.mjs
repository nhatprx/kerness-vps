// The Messages API as far as Claude Code and the proxy need it. A prompt with USETOOL in it gets a Bash call,
// one with ASKQ a question; anything else gets the text "ANSWER <n>".
import { createServer } from 'node:http';
import { listen } from './cleanup.mjs';

const QUESTION = { questions: [{ question: 'Which color?', header: 'Color', multiSelect: false,
  options: [{ label: 'Red', description: 'warm' }, { label: 'Blue', description: 'cold' }] }] };

function quotaHeaders(used) {
  const now = Math.floor(Date.now() / 1000), prefix = 'anthropic-ratelimit-unified';
  return {
    'content-type': 'text/event-stream', [`${prefix}-status`]: 'allowed',
    [`${prefix}-5h-utilization`]: used, [`${prefix}-5h-reset`]: String(now + 7200),
    [`${prefix}-7d-utilization`]: '0.2', [`${prefix}-7d-reset`]: String(now + 90_000),
  };
}

function toolCall(api, ask) {
  const n = ++api.count;
  const name = ask ? 'AskUserQuestion' : 'Bash';
  const input = ask ? QUESTION : { command: `mkdir made_${n}`, description: 'make dir' };
  const block = { type: 'tool_use', id: `toolu_${Date.now()}${n}`, name, input: {} };
  return [block, { type: 'input_json_delta', partial_json: JSON.stringify(input) }];
}

function stream(api, res, request) {
  const last = JSON.stringify(request.messages.slice(-2));
  const tool = request.tools?.length && /USETOOL|ASKQ/.test(last) && !/tool_result/.test(last);
  const send = event => res.write(`event: ${event.type}\ndata: ${JSON.stringify(event)}\n\n`);
  res.writeHead(200, quotaHeaders(api.used));
  send({ type: 'message_start', message: {
    id: `msg_${Date.now()}${api.count++}`, type: 'message', role: 'assistant', model: request.model, content: [],
    stop_reason: null, stop_sequence: null, usage: { input_tokens: 5, output_tokens: 1 },
  } });
  const [block, delta] = tool ? toolCall(api, /ASKQ/.test(last))
    : [{ type: 'text', text: '' }, { type: 'text_delta', text: `ANSWER ${api.count++}` }];
  send({ type: 'content_block_start', index: 0, content_block: block });
  send({ type: 'content_block_delta', index: 0, delta });
  send({ type: 'content_block_stop', index: 0 });
  send({ type: 'message_delta', delta: { stop_reason: tool ? 'tool_use' : 'end_turn', stop_sequence: null }, usage: { output_tokens: 5 } });
  send({ type: 'message_stop' });
  res.end();
}

function record(api, req, request) {
  api.log.push(JSON.stringify({
    api: req.url, session: req.headers['x-claude-code-session-id'], tools: (request.tools || []).length,
    msgs: request.messages.length, last: JSON.stringify(request.messages.at(-1).content).slice(-60_000),
  }));
}

export async function fakeApi() {
  const api = { log: [], count: 0, used: '0.5' };
  const server = createServer((req, res) => {
    let body = '';
    req.on('data', d => { body += d; });
    req.on('end', () => {
      if (!req.url.includes('/v1/messages') || req.url.includes('count_tokens')) {
        res.writeHead(200, { 'content-type': 'application/json' });
        return res.end('{"input_tokens":5}');
      }
      const request = JSON.parse(body);
      record(api, req, request);
      stream(api, res, request);
    });
  });
  return Object.assign(api, await listen(server));
}

/** An upstream that accepts everything and says nothing, for tests that only need the proxy to see a request. */
export function silentUpstream() {
  return listen(createServer((req, res) => {
    req.resume().on('end', () => {
      res.writeHead(200, { 'content-type': 'application/json' });
      res.end('{"content":[]}');
    });
  }));
}
