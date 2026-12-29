// Preloaded into a program a test starts (node --import): every connection to another computer goes to the receiver of
// the test instead (RECEIVER_PORT), and the host it was meant for is written down (HOSTS_LOG). So nothing leaves this
// computer, and what would have left can be read.
import { appendFileSync } from 'node:fs';
import net from 'node:net';

const LOCAL = new Set(['127.0.0.1', '::1', 'localhost']);
const real = net.Socket.prototype.connect;

// Node's http client hands the socket its options as the first item of a list.
net.Socket.prototype.connect = function (...args) {
  const list = Array.isArray(args[0]) ? args[0] : args;
  const options = list[0];
  if (typeof options !== 'object') throw new Error('a test expects connections with options');
  if (options.host && !LOCAL.has(options.host)) {
    appendFileSync(process.env.HOSTS_LOG, `${options.host}\n`);
    list[0] = { ...options, host: '127.0.0.1', port: Number(process.env.RECEIVER_PORT) };
  }
  return real.apply(this, args);
};
