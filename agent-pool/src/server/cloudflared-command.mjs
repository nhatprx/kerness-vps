// Runs one command of cloudflared to its end, for remote.mjs.

import { spawn } from 'node:child_process';
import { CLOSING, isEnding } from './shutdown.mjs';

/**
 * Resolves with { code, out }. Quitting the app ends the command: that is no result, so it throws then, and what
 * would follow the command (forgetting a tunnel that Cloudflare still has) does not happen.
 * @param bin the program, or null when there is none
 * @param onText gets what it prints
 * @param onChild gets the process while it runs, then null
 */
export function runCloudflared(bin, args, { cwd, env, timeoutMs, onText, onTimeout, onChild }) {
  return new Promise((resolve, reject) => {
    let out = '', timer = null;
    const end = code => {
      clearTimeout(timer);
      onChild(null);
      if (isEnding() && code !== 0) return reject(new Error(CLOSING));
      resolve({ code, out });
    };
    if (!bin || isEnding()) {
      out = 'cloudflared is not installed';
      return end(-1);
    }
    const child = spawn(bin, args, { cwd, env, stdio: ['ignore', 'pipe', 'pipe'], windowsHide: true });
    onChild(child);
    const take = d => {
      out += d;
      onText(d.toString());
    };
    child.stdout.on('data', take);
    child.stderr.on('data', take);
    timer = setTimeout(() => {
      onTimeout();
      child.kill();
    }, timeoutMs);
    child.on('error', e => {
      out = e.message;
      end(-1);
    });
    child.on('close', end);
  });
}
