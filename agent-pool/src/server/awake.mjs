// Keeps the computer from going to sleep while the pool runs. The screen may still turn off, and
// closing a laptop's lid still puts it to sleep.
//
// In the desktop app Electron does it (powerSaveBlocker, asked for over IPC). From source: caffeinate
// on macOS, systemd-inhibit on Linux. Both helpers go away with this process.

import { spawn } from 'node:child_process';
import { HOSTED } from './environment.mjs';
import { tellApp } from './shutdown.mjs';

export function createAwake() {
  const desktop = !!process.env.AP_DESKTOP && !!process.send;
  const supported = !HOSTED && (desktop || process.platform === 'darwin' || process.platform === 'linux');       // VPS Control: a server does not sleep
  let on = false, child = null;

  function start() {
    if (desktop) return void tellApp({ type: 'awake', on: true });
    const [cmd, args] = process.platform === 'darwin'
      ? ['caffeinate', ['-i', '-w', String(process.pid)]]
      // `cat` ends when this process does, since its stdin closes then.
      : ['systemd-inhibit', ['--what=idle:sleep', '--who=Agent Pool', '--why=The proxy is running', 'cat']];
    const c = spawn(cmd, args, { stdio: ['pipe', 'ignore', 'ignore'] });
    child = c;
    c.stdin.on('error', () => {});
    const gone = () => {
      if (child !== c) return;
      child = null;
      on = false;
    };
    c.on('error', e => {
      console.error(`Keep awake: ${e.message}`);
      gone();
    });
    c.on('close', gone);
  }
  function stop() {
    if (desktop) return void tellApp({ type: 'awake', on: false });
    const c = child;
    child = null;
    c?.stdin.end();
    c?.kill();
  }

  return {
    supported,
    get active() { return on; },
    set(want) {
      want = !!want && supported;
      if (want === on) return;
      on = want;
      if (want) start(); else stop();
    },
  };
}
