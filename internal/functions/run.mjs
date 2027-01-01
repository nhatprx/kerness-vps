// Runs one function in Node.js. systemd holds its door (file 3) and starts this when somebody knocks. It ends by itself
// when nobody comes for a while, and nobody gets lost then: whoever comes meanwhile waits at the door for the next one.
// Each answer closes its connection, or a request could arrive on an open one that is just going.
// File 4 is a door that only the VPS can reach, for the calls of a schedule.
import { createServer } from 'node:http'
import { Readable } from 'node:stream'
import { pathToFileURL } from 'node:url'
import { Worker } from 'node:worker_threads'

const number = name => Number(process.env[name])
const limit = number('KERNESS_TIMEOUT') * 1000, idle = number('KERNESS_IDLE') * 1000, most = number('KERNESS_CONCURRENCY')
const entry = process.env.KERNESS_ENTRY
const TRIGGER = 'kerness-trigger' // nobody outside can set it
for (const name of Object.keys(process.env)) if (name.startsWith('KERNESS_')) delete process.env[name]

// The deadline of each request. A function that never lets go of the processor cannot be stopped from its own thread.
const deadlines = new BigInt64Array(new SharedArrayBuffer(8 * most))
new Worker(`
  const { workerData: deadlines } = require('node:worker_threads')
  setInterval(() => {
    const now = BigInt(Date.now())
    for (let i = 0; i < deadlines.length; i++) {
      const end = Atomics.load(deadlines, i)
      if (!end || now < end + 500n) continue
      require('node:fs').writeSync(2, 'The function took too long, and was ended\\n')
      process.kill(process.pid, 'SIGKILL')
    }
  }, 250)`, { eval: true, env: {}, workerData: deadlines }).unref()

let running = 0, isLeaving = false, timer
const servers = []

function leave() {
  if (isLeaving) return
  isLeaving = true
  clearTimeout(timer)
  let open = servers.length
  for (const server of servers) server.close(() => { if (!--open) process.exit() })
}
function rest() {
  clearTimeout(timer)
  if (!running && !isLeaving) timer = setTimeout(leave, idle)
}
process.on('SIGTERM', leave)

function say(res, status, text) {
  if (res.headersSent) return void res.destroy()
  res.writeHead(status, { 'content-type': 'text/plain; charset=utf-8' }).end(text + '\n')
}

const { promise: load, resolve: begin } = Promise.withResolvers() // an error in the file of the function is the answer to each request, and not a program that starts again and again
async function answer(req, res, trigger) {
  res.setHeader('connection', 'close')
  if (running >= most) {
    res.setHeader('retry-after', '1')
    return say(res, 429, 'This function is busy')
  }
  clearTimeout(timer)
  running++
  const slot = deadlines.indexOf(0n)
  Atomics.store(deadlines, slot, BigInt(Date.now() + limit))
  let isLate = false
  const gone = new AbortController()
  res.on('close', () => gone.abort())
  const end = Promise.withResolvers()
  const clock = setTimeout(() => {
    isLate = true
    console.error(`The function did not answer within ${limit / 1000} seconds`)
    say(res, 504, 'This function took too long')
    gone.abort()
    end.resolve()
  }, limit)
  const work = async () => {
    const handle = await load
    const headers = new Headers()
    for (let i = 0; i < req.rawHeaders.length; i += 2) if (req.rawHeaders[i].toLowerCase() !== TRIGGER) headers.append(req.rawHeaders[i], req.rawHeaders[i + 1])
    if (trigger) headers.set(TRIGGER, trigger)
    const isSecure = req.headers['x-forwarded-proto'] === 'https'
    const hasBody = req.method !== 'GET' && req.method !== 'HEAD'
    const given = await handle(new Request(new URL(req.url.replace(/^\/+/, '/'), `${isSecure ? 'https' : 'http'}://${req.headers.host || 'localhost'}`), {
      method: req.method, headers, signal: gone.signal, ...hasBody && { body: Readable.toWeb(req), duplex: 'half' },
    }))
    if (isLate || res.destroyed) return
    const response = given instanceof Response ? given
      : given === undefined || given === null ? new Response(null, { status: 204 })
        : typeof given === 'string' ? new Response(given) : Response.json(given)
    res.statusCode = response.status
    for (const [name, value] of response.headers) if (name !== 'set-cookie' && name !== 'connection') res.setHeader(name, value)
    if (response.headers.getSetCookie().length) res.setHeader('set-cookie', response.headers.getSetCookie())
    if (!response.body || req.method === 'HEAD') return void res.end()
    for await (const part of response.body) {
      if (res.destroyed) return
      if (!res.write(part)) await new Promise(next => { res.once('drain', next); res.once('close', next) })
    }
    res.end()
  }
  await Promise.race([end.promise, work().catch(error => {
    if (isLate || gone.signal.aborted) return
    console.error(error)
    say(res, 500, 'This function failed')
  })])
  clearTimeout(clock)
  Atomics.store(deadlines, slot, 0n)
  running--
  if (isLate) leave() // what it still does cannot be stopped otherwise. Whoever is being answered here may finish
  rest()
}

const listen = (fd, trigger) => {
  const server = createServer((req, res) => void answer(req, res, trigger))
  servers.push(server)
  return new Promise((done, fail) => server.on('error', fail).listen({ fd }, done))
}
if (process.argv[2] !== 'check') {
  await listen(3)
  if (process.env.LISTEN_FDS === '2') await listen(4, 'schedule')
  for (const name of ['LISTEN_FDS', 'LISTEN_PID', 'LISTEN_FDNAMES']) delete process.env[name]
  // Who waits at the door comes in first. If the function takes all memory right at its start, they would otherwise start it
  // again and again.
  await new Promise(done => setImmediate(() => setImmediate(done)))
}
load.catch(() => {}) // each request says it
begin(import(pathToFileURL(entry).href).then(found => {
  const given = found.default?.default ?? found.default ?? found.handler // the first is from a file that was compiled to CommonJS
  const handle = typeof given === 'function' ? given : typeof given?.fetch === 'function' ? given.fetch.bind(given) : null
  if (!handle) throw new Error('The function needs "export default" with a function that takes a Request and returns a Response')
  return handle
}))
if (process.argv[2] === 'check') {
  await load.then(() => process.exit(0), error => { console.error(error); process.exit(1) })
}
// What goes wrong outside of a request ends this process, like any other of Node.js. The next request starts a new one.
rest()
