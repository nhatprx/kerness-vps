// The agent sessions the proxy of this pool knows.

import { connect } from 'node:net';
import { readConfig } from './pool-config.mjs';
import { askIfUp } from './proxy-status.mjs';

/** None as well when the proxy does not answer. */
export async function poolSessions() {
  return (await askIfUp(await readConfig(), '/teamclaude/chats'))?.sessions || [];
}
/** Whether nothing listens there. A computer that is too busy to answer is not that. */
const isOff = port => new Promise(done => {
  const socket = connect({ port, host: '127.0.0.1', timeout: 2000 });
  const say = off => {
    socket.destroy();
    done(off);
  };
  socket.on('connect', () => say(false)).on('timeout', () => say(false)).on('error', e => say(e.code === 'ECONNREFUSED'));
});
/**
 * None when the proxy is off, since nobody can be at work through it. Rejects when it does not answer: for whoever must not
 * take that for "nobody is at work".
 */
export async function poolSessionsForSure() {
  const cfg = await readConfig(), port = cfg?.proxy?.port;
  if (port && await isOff(port)) return [];
  const answer = await askIfUp(cfg, '/teamclaude/chats');
  if (!Array.isArray(answer?.sessions)) throw new Error('The proxy did not say which sessions there are.');
  return answer.sessions;
}
