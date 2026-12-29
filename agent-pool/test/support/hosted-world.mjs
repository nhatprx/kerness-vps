// VPS Control: the app as the service of the VPS starts it (AP_HOSTED=1), with its real engine, on socket files in a
// throwaway folder. Anthropic and OpenAI are one stand-in, which every program of the app is sent to.
import { spawn } from 'node:child_process';
import { existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { createServer, request } from 'node:http';
import { dirname, join } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { isolatedEnv, ROOT } from './app-server.mjs';
import { exited, freePort, listen, stop, throwawayFolder, track } from './cleanup.mjs';
import { until } from './wait.mjs';

const SUPPORT = dirname(fileURLToPath(import.meta.url));
const preload = name => `--import=${pathToFileURL(join(SUPPORT, name)).href}`;
export const POOL_KEY = 'tc-made-up-pool-key';
/** An account that needs no sign-in. */
export const ACCOUNT = { id: 'id-a', name: 'a@example.com', type: 'oauth', accessToken: 'access-a', refreshToken: 'refresh-a' };

const claims = data => `x.${Buffer.from(JSON.stringify(data)).toString('base64url')}.x`;
const TOKENS = {
  access_token: 'access-new', refresh_token: 'refresh-new', expires_in: 8 * 3600,
  id_token: claims({ email: 'codex@example.com', 'https://api.openai.com/auth': { chatgpt_account_id: 'made-up', chatgpt_plan_type: 'plus' } }),
};
const PROFILE = {
  account: { uuid: 'made-up-account', email: 'claude@example.com', has_claude_max: true },
  organization: { uuid: 'made-up-organization', name: 'claude@example.com', organization_type: 'claude_max' },
};

/** Takes `good-code` for a sign-in and answers messages. `codes` are those that arrived. */
async function provider() {
  const codes = [];
  const server = createServer(async (req, res) => {
    let text = '';
    for await (const part of req) text += part;
    const say = (status, body) => res.writeHead(status, { 'content-type': 'application/json' }).end(JSON.stringify(body));
    if (req.url.endsWith('/oauth/token')) {
      const { code } = JSON.parse(text);
      codes.push(code);
      return code === 'good-code' ? say(200, TOKENS) : say(400, { error: 'invalid_grant' });
    }
    if (req.url.endsWith('/oauth/profile')) return say(200, PROFILE);
    if (req.url.startsWith('/v1/messages')) return say(200, { content: [], by: req.headers.authorization });
    say(404, {});
  });
  return Object.assign({ codes }, await listen(server));
}

/** One request over a socket file or to a port, with everything as given. An upgrade that was let in gives 101. */
export function ask(place, path, { method = 'GET', headers = {}, body } = {}) {
  const where = typeof place === 'number' ? { host: '127.0.0.1', port: place } : { socketPath: place };
  return new Promise((done, failed) => {
    const req = request({ ...where, path, method, headers, agent: false, timeout: 20_000 }, res => {
      let text = '';
      res.on('data', d => { text += d; });
      res.on('end', () => done({ status: res.statusCode, headers: res.headers, text }));
    });
    req.on('upgrade', (res, socket) => {
      socket.destroy();
      done({ status: res.statusCode, headers: res.headers, text: '' });
    });
    req.on('timeout', () => req.destroy(new Error(`no answer: ${method} ${path}`)));
    req.on('error', failed);
    req.end(body);
  });
}

/** What the page follows: a command with what it says, how it ended, and a way to answer it. */
function follow(w, id) {
  const job = { id, said: '', exit: undefined };
  const headers = { host: w.host, 'x-ui-token': w.token };
  request({ socketPath: w.pageSocket, path: `/api/jobs/${id}/stream`, headers, agent: false }, res => {
    let rest = '';
    res.on('data', d => {
      const events = (rest + d).split('\n\n');
      rest = events.pop();
      for (const line of events) {
        const m = JSON.parse(line.replace(/^data: /, ''));
        if (m.t) job.said += m.t;
        if ('exit' in m) job.exit = m.exit;
      }
    });
    res.on('error', () => {});
  }).on('error', () => {}).end();
  job.answer = text => w.post(`/api/jobs/${id}/stdin`, { text });
  job.says = pattern => until(`it says ${pattern}`, () => job.said.match(pattern), 20_000, () => job.said);
  job.ended = () => until('the end of the command', () => job.exit !== undefined && { exit: job.exit, said: job.said }, 20_000, () => job.said);
  return job;
}

/**
 * @param config of the pool; without it there is no file yet
 * @param preloads more files of test/support that every program of the app loads first
 * @param env more of the environment @param prepare gets the folders before the app starts
 */
export async function hostedWorld({ config, preloads = [], env: more = {}, prepare } = {}) {
  const dir = throwawayFolder(), data = join(dir, 'data'), run = join(dir, 'run'), service = await provider(), port = await freePort();
  mkdirSync(data);
  mkdirSync(run);
  const file = join(data, 'agent-pool.json');
  const w = {
    dir, data, port, service, home: join(dir, 'home'), pageSocket: join(run, 'page.sock'), shareSocket: join(run, 'share.sock'),
    host: '127.0.0.1:4747', said: '', refusedLog: join(dir, 'refused'),
    env: {
      ...isolatedEnv(dir), AP_HOSTED: '1', AP_PAGE_SOCKET: join(run, 'page.sock'), AP_SHARE_SOCKET: join(run, 'share.sock'),
      AP_DATA_DIR: data, TC_PORT: String(port), AP_TELEGRAM_API: 'http://127.0.0.1:9', AP_ALERT_MS: '700',
      NODE_OPTIONS: ['fake-sign-in.mjs', ...preloads].map(preload).join(' '), SIGN_IN_URL: service.url,
      REFUSED_LOG: join(dir, 'refused'), ...more,
    },
  };
  w.config = () => JSON.parse(readFileSync(file, 'utf8'));
  w.write = c => writeFileSync(file, typeof c === 'string' ? c : JSON.stringify({ autoUpdate: false, upstream: service.url, ...c }));
  if (config) w.write(config);
  prepare?.(w);

  w.launch = () => {
    const child = track(spawn(process.execPath, [join(ROOT, 'src', 'server', 'server.mjs')], { env: w.env, stdio: ['ignore', 'pipe', 'pipe'] }));
    for (const out of [child.stdout, child.stderr]) out.on('data', d => { w.said += d; });
    w.child = child;
    return child;
  };
  w.page = (path, options = {}) => ask(w.pageSocket, path, { ...options, headers: { host: w.host, 'x-ui-token': w.token, ...options.headers } });
  const answer = r => ({ status: r.status, body: JSON.parse(r.text) });
  w.get = async path => answer(await w.page(path));
  w.post = async (path, body = {}) => answer(await w.page(path, { method: 'POST', body: JSON.stringify(body) }));
  w.overview = async () => (await w.get('/api/overview')).body;
  w.start = async () => {
    w.launch();
    const page = await until('the page', () => {
      if (exited(w.child)) throw new Error(`the app ended: ${w.said}`);
      return existsSync(w.pageSocket) && ask(w.pageSocket, '/', { headers: { host: w.host } }).catch(() => null);
    }, 30_000, () => w.said);
    [, w.token] = page.text.match(/const TOKEN = '([^']+)'/);
  };
  /** Ends the app as systemd does, and starts it again. */
  w.stop = () => stop(w.child);
  w.restart = async () => {
    await w.stop();
    await w.start();
  };
  w.up = (on = true) => until(`the proxy is ${on ? 'on' : 'off'}`, async () => (await w.overview()).up === on, 30_000, () => w.said);
  w.job = async args => {
    const r = await w.post('/api/run', { args });
    if (r.status !== 200) return r;
    return follow(w, r.body.id);
  };
  w.device = async name => {
    const r = await w.post('/api/remote/device-add', { name });
    if (r.status !== 200) throw new Error(JSON.stringify(r.body));
    return r.body.key;
  };
  /** A message to Claude, the way a device sends it. */
  w.message = (key, { place = w.shareSocket, path = '/v1/messages', ...options } = {}) => ask(place, path, {
    method: 'POST', body: '{"model":"claude-sonnet-5-5","max_tokens":1,"messages":[{"role":"user","content":"hi"}]}', ...options,
    headers: { ...(key && { 'x-api-key': key }), 'content-type': 'application/json', ...options.headers },
  });
  w.close = async () => {
    await w.stop();
    service.close();
  };
  try {
    await w.start();
  } catch (e) {
    await w.close();
    throw e;
  }
  return w;
}
