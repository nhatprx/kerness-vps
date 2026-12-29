// Refuses every connection that would leave this computer, and remembers it. Imported by a test, or preloaded into a
// program a test starts (node --import): a mistake there then fails the test and does not reach anybody.
import { appendFileSync } from 'node:fs';
import net from 'node:net';

const LOCAL = new Set(['127.0.0.1', '::1', 'localhost', '::ffff:127.0.0.1']);
export const refused = [];
const real = net.Socket.prototype.connect;

// net.connect hands the socket its arguments already sorted into an array; other callers pass them as they are.
function target(args) {
  const first = Array.isArray(args[0]) ? args[0][0] : args[0];
  if (typeof first === 'object') return first.path ? null : first.host || 'localhost';
  if (typeof first === 'string' && !/^\d+$/.test(first)) return null;
  return typeof args[1] === 'string' ? args[1] : 'localhost';
}

net.Socket.prototype.connect = function (...args) {
  const host = target(args);
  if (host !== null && !LOCAL.has(host)) {
    refused.push(host);
    if (process.env.REFUSED_LOG) appendFileSync(process.env.REFUSED_LOG, `${host}\n`);
    throw new Error(`a test tried to reach ${host}`);
  }
  return real.apply(this, args);
};
