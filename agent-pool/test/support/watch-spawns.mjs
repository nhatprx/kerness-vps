// Preloaded into the app a test starts (node --import): notes in EVENTS_LOG when the app is ready to be stopped and
// when it starts cloudflared, so that a test can stop it exactly in between and see what is left. With TAKE_PORT the
// port of the page is taken at that moment, after the app has found it free.
import childProcess from 'node:child_process';
import { appendFileSync } from 'node:fs';
import { syncBuiltinESMExports } from 'node:module';
import { createServer } from 'node:net';

const note = line => appendFileSync(process.env.EVENTS_LOG, `${line}\n`);
if (process.argv[1]?.endsWith('server.mjs')) {
  const { spawn } = childProcess;
  childProcess.spawn = (file, ...rest) => {
    const child = spawn(file, ...rest);
    if (/cloudflared/.test(file)) {
      note(`tunnel ${child.pid}`);
      if (process.env.TAKE_PORT) createServer().listen(Number(process.env.UI_PORT), '127.0.0.1');
    }
    return child;
  };
  syncBuiltinESMExports();
  process.on('newListener', event => {
    if (event !== 'disconnect') return;
    note('stoppable');
    // Holds the app there, so that a stop sent now is the first thing it hears.
    Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, 1000);
  });
}
