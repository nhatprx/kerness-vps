// Stands in for cloudflared: copied into <data>/remote with a first line naming this Node. It talks to nobody.
// behave.json beside it says how each command goes; calls.jsonl lists how it was called.
const fs = require('node:fs');
const path = require('node:path');

const here = __dirname, args = process.argv.slice(2), home = process.env.HOME;
const how = path.join(here, 'behave.json');
const behave = fs.existsSync(how) ? JSON.parse(fs.readFileSync(how, 'utf8')) : {};
const after = flag => args[args.indexOf(flag) + 1];
fs.appendFileSync(path.join(here, 'calls.jsonl'), JSON.stringify({ args, home, pid: process.pid, godebug: process.env.GODEBUG }) + '\n');

// Stays until it is stopped, and leaves when the test that started it is gone.
function stay() {
  const parent = process.ppid;
  setInterval(() => { if (process.ppid !== parent) process.exit(1); }, 200);
  setTimeout(() => process.exit(1), 120_000);
}
function fail(text) {
  process.stderr.write(`${text}\n`);
  process.exitCode = 1;
}

const commands = {
  '--version': () => console.log('cloudflared version 0.0.0 (made up)'),
  login() {
    console.log('Open this: https://dash.cloudflare.com/argotunnel?callback=made-up');
    if (behave.login === 'hang') return stay();
    if (behave.login !== 'fail') fs.writeFileSync(path.join(home, '.cloudflared', 'cert.pem'), 'made up');
  },
  create() {
    if (behave.create === 'fail') return fail('could not create');
    fs.writeFileSync(after('--credentials-file'), '{}', { mode: 0o644 });
    console.log(`Created tunnel\n${JSON.stringify({ id: 'tunnel-1', name: args.at(-1) })}`);
  },
  route() {
    if (behave.route === 'exists') return fail('An A, AAAA, or CNAME record with that host already exists.');
    if (behave.route === 'fail') return fail('zone not found');
    console.log(`INF Added CNAME ${behave.added || args.at(-1)} which will route to this tunnel`);
  },
  cleanup: () => (behave.cleanup === 'hang' ? stay() : console.log('cleaned')),
  delete() {
    if (behave.delete === 'hang') return stay();
    if (behave.delete === 'fail') return fail('cannot delete');
    console.log('deleted');
  },
  run() {
    fs.writeFileSync(path.join(here, 'gateway'), after('--url'));
    if (behave.run === 'exit') { process.exitCode = 3; return; }
    console.error('INF Registered tunnel connection connIndex=0');
    stay();
  },
};

commands[['--version', 'login', 'create', 'route', 'cleanup', 'delete', 'run'].find(c => args.includes(c))]();
