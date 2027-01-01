// What "incus exec" does in the machine for functions, without that machine: no systemd starts a function here, but each call
// starts the real run.mjs for itself. So this has the whole way from the dashboard to the code of a person and back.
// Not in here: the walls around a function, its limits and its schedules. deploy/test-vps.sh has those.
// Usage: functions.mjs MACHINE INCUS-OPTIONS -- timeout -k 15 SECONDS sh -c SCRIPT step.sh STEP WORDS
import { execFileSync, spawn } from 'node:child_process'
import { closeSync, cpSync, existsSync, mkdirSync, openSync, readdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { createServer } from 'node:net'

const [machine, ...rest] = process.argv.slice(2)
const command = rest.slice(rest.indexOf('--') + 1)
const at = command.indexOf('step.sh')
if (at < 0) process.exit(0) // whether systemd answers
const [step, name, ...words] = command.slice(at + 1)
const root = `/tmp/functions/${machine}`, code = `${root}/code`, live = `${root}/live`, envs = `${root}/env`, output = `${root}/output`
for (const folder of [code, live, envs, output, `${root}/lib`]) mkdirSync(folder, { recursive: true })
const input = () => readFileSync(0)
const unpack = folder => { mkdirSync(folder, { recursive: true }); execFileSync('tar', ['-x', '-f', '-', '-C', folder, '--no-same-owner'], { input: input() }) }

/** The environment of a function, from the file that systemd would read. */
function envOf([number, , entry, , timeout, concurrency]) {
  const own = readFileSync(`${envs}/${name}-${number}`, 'utf8').split('\n').filter(Boolean).map(line => /^(\w+)="(.*)"$/.exec(line)).map(([, key, value]) => [key, value.replace(/\\(.)/g, '$1')])
  return { PATH: process.env.PATH, ...Object.fromEntries(own), KERNESS_ENTRY: `${code}/${name}/${number}/${entry}`, KERNESS_TIMEOUT: timeout, KERNESS_CONCURRENCY: concurrency, KERNESS_IDLE: '300' }
}

switch (step) {
  case 'setup': unpack(`${root}/lib`); break
  case 'state': for (const one of readdirSync(live)) console.log(one, JSON.parse(readFileSync(`${live}/${one}`, 'utf8'))[0]); break
  case 'code': unpack(`${code}/${name}/${words[0]}`); break
  case 'again': cpSync(`${code}/${name}/${words[0]}`, `${code}/${name}/${words[1]}`, { recursive: true }); break
  case 'check': {
    writeFileSync(`${envs}/${name}-${words[0]}`, input())
    if (!existsSync(`${code}/${name}/${words[0]}/${words[2]}`)) process.exit(84)
    const check = spawn('node', [`${root}/lib/run.mjs`, 'check'], { env: envOf(words), stdio: ['ignore', 2, 2] })
    if (await new Promise(done => check.on('exit', done)) !== 0) process.exit(87)
    break
  }
  case 'live': writeFileSync(`${live}/${name}`, JSON.stringify(words)); break
  case 'remove': rmSync(`${live}/${name}`, { force: true }); rmSync(`${code}/${name}`, { recursive: true, force: true }); rmSync(`${output}/${name}`, { force: true }); break
  case 'output': if (existsSync(`${output}/${name}`)) process.stdout.write(readFileSync(`${output}/${name}`)); break
  case 'call': {
    const [method, path, type] = words, body = input()
    const door = createServer()
    await new Promise(done => door.listen(0, '127.0.0.1', done))
    const { port } = door.address()
    const log = openSync(`${output}/${name}`, 'a')
    const program = spawn('node', [`${root}/lib/run.mjs`], { env: { ...envOf(JSON.parse(readFileSync(`${live}/${name}`, 'utf8'))), LISTEN_FDS: '1' }, stdio: ['ignore', log, log, door._handle.fd] })
    closeSync(log)
    door.close() // or this would take the visitor itself
    const begin = performance.now()
    const answer = await fetch(`http://127.0.0.1:${port}${path}`, { method, headers: { 'content-type': type }, ...(method !== 'GET' && { body }) }).catch(() => null)
    const text = await answer?.text()
    program.kill('SIGKILL')
    if (!answer) process.exit(90)
    process.stdout.write(`${answer.status} ${((performance.now() - begin) / 1000).toFixed(6)}\n${text}`)
    process.exit(0)
  }
}
