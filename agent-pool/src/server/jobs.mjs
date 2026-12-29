// One-shot engine commands: with streamed output and stdin, or run to the end for data the page renders.

import { demoSwitch } from './demo.mjs';
import { spawnEngine } from './engine.mjs';
import { DEMO } from './environment.mjs';
import { emit, finish } from './live-output.mjs';

const MAX_KEPT = 30, MAX_MS = 15 * 60_000;

/** Runs a command to completion and returns its output. */
export function runCapture(args, timeoutMs = 20_000) {
  return new Promise(res => {
    const child = spawnEngine(args, 'ignore');
    let out = '', err = '';
    child.stdout.on('data', d => { out += d; });
    child.stderr.on('data', d => { err += d; });
    const t = setTimeout(() => child.kill('SIGTERM'), timeoutMs);
    const end = result => {
      clearTimeout(t);
      res(result);
    };
    child.on('close', code => end({ code, out, err }));
    child.on('error', e => end({ code: -1, out, err: e.message }));
  });
}

export function createJobs() {
  const jobs = new Map();
  let seq = 0;

  function add(fields) {
    const job = { id: String(++seq), listeners: new Set(), started: Date.now(), ...fields };
    jobs.set(job.id, job);
    return job;
  }

  function startEngine(args) {
    const child = spawnEngine(args, 'pipe');
    const job = add({ args, child, out: '', running: true, code: null });
    child.stdout.on('data', d => emit(job, d.toString()));
    child.stderr.on('data', d => emit(job, d.toString()));
    child.on('error', e => emit(job, `\n[ui] ${e.message}\n`));
    child.on('close', code => finish(job, code));
    child.stdin.on('error', () => {});
    const timer = setTimeout(() => {
      if (!job.running) return;
      emit(job, '\n[ui] over 15 minutes, stopping the command.\n');
      child.kill('SIGTERM');
    }, MAX_MS);
    child.on('close', () => clearTimeout(timer));
    for (const [k, j] of jobs) if (!j.running && jobs.size > MAX_KEPT) jobs.delete(k);
    return job;
  }

  // switch / release need a running server; in demo they act on the simulation.
  function startDemo(args) {
    const [command, name] = args;
    let out;
    if (command === 'release') out = `[demo] Released the conversations on "${name}"\n`;
    else if (!name) out = '[demo] switch needs an account name\n';
    else {
      demoSwitch(name);
      out = `[demo] Now preferring "${name}"\n`;
    }
    return add({ args, child: null, out, running: false, code: 0 });
  }

  return {
    start: args => (DEMO && (args[0] === 'switch' || args[0] === 'release') ? startDemo(args) : startEngine(args)),
    get: id => jobs.get(id),
    running: () => [...jobs.values()].filter(j => j.running),
    close() { for (const j of jobs.values()) if (j.running) j.child.kill('SIGTERM'); },
  };
}
