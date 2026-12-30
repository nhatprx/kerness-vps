// Requests the way a program with HTTPS_PROXY makes them: through a tunnel that the proxy opens itself.
import assert from 'node:assert/strict';
import { request } from 'node:http';
import { connect as connectHttp2 } from 'node:http2';
import { connect as connectTls } from 'node:tls';
import { UPSTREAM } from './engine-world.mjs';
import { POOL_KEY } from './remote-world.mjs';

/** An HTTP/2 connection to the proxy in the place of the upstream, as a program with HTTPS_PROXY has it. Keys of devices open none. */
export async function tunnel(t, port) {
  const auth = `Basic ${Buffer.from(`${POOL_KEY}:`).toString('base64')}`;
  const req = request({ host: '127.0.0.1', port, method: 'CONNECT', path: `${UPSTREAM}:443`, headers: { 'proxy-authorization': auth } });
  const [answer, socket] = await new Promise((done, failed) => req.on('connect', (...got) => done(got)).on('error', failed).end());
  assert.equal(answer.statusCode, 200);
  // The certificate is one the proxy made for itself a moment ago.
  const secure = connectTls({ socket, servername: UPSTREAM, ALPNProtocols: ['h2'], rejectUnauthorized: false });
  const session = connectHttp2(`https://${UPSTREAM}`, { createConnection: () => secure });
  // After the test the proxy is ended first, which on Windows resets this connection. A request under way fails by itself.
  if (process.platform === 'win32') session.on('error', () => {});
  t.after(() => session.destroy());
  return path => new Promise((done, failed) => {
    let status;
    const stream = session.request({ ':path': path, ':method': 'POST', ':scheme': 'other', 'content-type': 'application/json' });
    stream.on('response', headers => { status = headers[':status']; });
    stream.on('error', failed).on('end', () => done(status)).resume().end('{"model":"m","max_tokens":1,"messages":[]}');
  });
}
