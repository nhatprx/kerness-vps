// Preloaded into an engine: what it lets take five minutes takes two seconds. Every other time stays.
const real = globalThis.setTimeout;
globalThis.setTimeout = Object.assign((run, ms, ...args) => real(run, ms === 300_000 ? 2000 : ms, ...args), real);
