// Gets the program for this computer from the releases at GitHub, checks it against the owner's signature, and runs it.
// Nothing here is trusted because of where it comes from: the signature decides, also for what is in the cache.
import { spawn, spawnSync } from 'node:child_process'
import crypto from 'node:crypto'
import fsp from 'node:fs/promises'
import os from 'node:os'
import path from 'node:path'

const RELEASES = 'https://github.com/nhatprx/vps-controller/releases'
// The oldest version with these commands. Somebody who takes over the repository cannot go back behind it.
const LEAST = '1.0.0'
const LIST = 'release.json'
const VERSION = /^(0|[1-9]\d{0,5})\.(0|[1-9]\d{0,5})\.(0|[1-9]\d{0,5})$/
const MAX_LIST = 64 << 10
const MAX_PROGRAM = 200 << 20
const MAX_REDIRECTS = 5
const STALLED = 60_000
const GONE = 10 // the program has removed everything, see cmd/vps-setup

// The options are for tests.
export async function main(args, { keys, base = process.env.VPS_RELEASES || RELEASES, cache = cacheFolder(), stalled = STALLED } = {}) {
  if (parseInt(process.versions.node) < 20) throw new Error(`This needs Node.js 20 or newer, and here is ${process.version}`)
  // The program asks for more rights itself. Everything here would belong to root afterwards.
  if (process.getuid?.() === 0 && process.env.SUDO_USER) throw new Error('Run this without sudo. It asks for your password when it needs it')
  args = args.map((arg, i) => i === 0 ? arg.replace(/^\//, '') : arg) // "/add", as in the prompt of vps-setup
  const from = { base, cache, stalled }
  const release = await newest(keys ?? await ownKeys(), from)
  const program = await get(release, fileFor(args, process), from)
  const code = await run(program, args)
  if (code !== GONE) return code
  const left = await clear(cache)
  if (left.length) console.error(`\n  Another program still uses this. Delete it later:\n${left.map(file => `    ${file}\n`).join('')}`)
  return 0
}

export function cacheFolder(env = process.env, platform = process.platform, home = os.homedir()) {
  if (platform === 'win32') return path.join(env.LOCALAPPDATA || path.join(home, 'AppData', 'Local'), 'VPS Control')
  if (platform === 'darwin') return path.join(home, 'Library', 'Caches', 'vps-controller')
  // The standard says that a relative path does not count.
  const caches = path.isAbsolute(env.XDG_CACHE_HOME ?? '') ? env.XDG_CACHE_HOME : path.join(home, '.cache')
  return path.join(caches, 'vps-controller')
}

// fileFor picks the small program for a computer that only connects.
export function fileFor([command], { platform, arch }) {
  const program = command === 'connect' || command === 'disconnect' ? 'vps-connect' : 'vps-setup'
  const system = { win32: 'windows', darwin: 'darwin', linux: 'linux' }[platform]
  let cpu = { x64: 'amd64', arm64: 'arm64' }[arch]
  if (!system || !cpu) throw new Error(`This does not work on ${platform} ${arch}`)
  // There is none for Windows on Arm, but it runs the one for x64.
  if (program === 'vps-setup' && system === 'windows') cpu = 'amd64'
  return `${program}-${system}-${cpu}${system === 'windows' ? '.exe' : ''}`
}

const ownKeys = async () => (await fsp.readFile(new URL('release.pub', import.meta.url), 'utf8')).split(/\s+/).filter(Boolean)

// open wants one signature that fits one key, so that the key can change without leaving anybody behind.
function open(raw, keys) {
  try {
    const { release: text, signatures } = JSON.parse(raw)
    if (signatures.some(signature => keys.some(key => fits(text, signature, key)))) {
      const release = JSON.parse(text)
      // The key may sign other things as well.
      if (release.product === 'vps-control' && VERSION.test(release.version) && release.files) return release
    }
  } catch { /* not even a list */ }
  throw new Error('The list of programs is not signed with the key of VPS Control, so it is refused')
}

function fits(text, signature, key) {
  try {
    const der = Buffer.concat([Buffer.from('302a300506032b6570032100', 'hex'), Buffer.from(key, 'base64')])
    return crypto.verify(null, Buffer.from(text), crypto.createPublicKey({ key: der, format: 'der', type: 'spki' }), Buffer.from(signature, 'base64'))
  } catch {
    return false // a kind of signature that is newer than this launcher must not spoil the others
  }
}

// As numbers: as text, 1.10.0 would be older than 1.9.0.
function isOlder(version, than) {
  const [a, b] = [version, than].map(v => v.split('.').map(Number))
  const i = a.findIndex((n, i) => n !== b[i])
  return i >= 0 && a[i] < b[i]
}

// newest is the last release, or the one of the last time without a connection.
async function newest(keys, { base, cache, stalled }) {
  let known
  try { known = open(await fsp.readFile(path.join(cache, LIST), 'utf8'), keys) } catch { /* the first time, or damaged */ }
  if (known && isOlder(known.version, LEAST)) known = undefined
  let raw
  try {
    raw = (await download(`${base}/latest/download/${LIST}`, MAX_LIST, stalled)).toString()
  } catch (err) {
    if (!known) throw err
    console.error(`  ${err.message}. So this is version ${known.version} from the last time.`)
    return known
  }
  const release = open(raw, keys)
  if (isOlder(release.version, known?.version ?? LEAST)) {
    throw new Error(`GitHub offers version ${release.version}, which is older than ${known ? `${known.version}, the last one on this computer` : LEAST}. It is refused`)
  }
  release.raw = raw
  return release
}

async function get(release, name, { base, cache, stalled }) {
  const want = Object.hasOwn(release.files, name) ? release.files[name] : null
  if (!want) throw new Error(`Version ${release.version} has no program for this computer (${name})`)
  const folder = path.join(cache, release.version)
  const file = path.join(folder, name)
  if (!await fsp.readFile(file).then(now => sha256(now) === want.sha256, () => false)) {
    if (!(want.size > 0 && want.size <= MAX_PROGRAM)) throw new Error('The list of programs is damaged')
    const content = await download(`${base}/download/v${release.version}/${name}`, want.size, stalled, progress(want.size))
    if (sha256(content) !== want.sha256) throw new Error('The download is damaged or was exchanged, so it is refused. Please try again')
    await fsp.mkdir(folder, { recursive: true, mode: 0o700 })
    await replace(file, content, 0o700)
  }
  // Only now, so that a download that fails leaves the last version usable without a connection.
  if (release.raw) await replace(path.join(cache, LIST), release.raw)
  for (const old of await fsp.readdir(cache)) {
    // Windows keeps a program that still runs. It goes the next time.
    if (VERSION.test(old) && old !== release.version) await fsp.rm(path.join(cache, old), { recursive: true, force: true, maxRetries: 2, retryDelay: 100 }).catch(() => {})
  }
  return file
}

const sha256 = content => crypto.createHash('sha256').update(content).digest('hex')
const wait = ms => new Promise(done => setTimeout(done, ms))

// replace never leaves half a file, also when two of these run at once.
async function replace(file, content, mode = 0o600) {
  const next = `${file}.${crypto.randomBytes(6).toString('hex')}`
  try {
    await fsp.writeFile(next, content, { mode, flag: 'wx' })
    for (let tries = 1; ; tries++) {
      try { return await fsp.rename(next, file) } catch (err) {
        // Windows refuses for a moment while another one of these, or a virus scanner, has the file open.
        const now = await fsp.readFile(file).catch(() => null)
        if (now?.equals(Buffer.from(content))) return
        if (tries === 20) throw err
        await wait(100)
      }
    }
  } finally {
    await fsp.rm(next, { force: true })
  }
}

// clear deletes all that it can, and returns the files that it could not.
async function clear(folder) {
  const left = []
  for (const entry of await fsp.readdir(folder, { withFileTypes: true }).catch(() => [])) {
    const file = path.join(folder, entry.name)
    if (entry.isDirectory()) left.push(...await clear(file))
    // Windows can need a moment to let go of a program that has just ended. Node.js only tries again with "recursive".
    else await fsp.rm(file, { recursive: true, force: true, maxRetries: 5, retryDelay: 100 }).catch(() => left.push(file))
  }
  if (!left.length) await fsp.rm(folder, { recursive: true, force: true, maxRetries: 5, retryDelay: 100 }).catch(() => left.push(folder))
  return left
}

async function download(url, most, stalled, onData = () => {}) {
  const stop = new AbortController()
  const timer = setTimeout(() => stop.abort(new Error('it stopped answering')), stalled)
  try {
    const res = await follow(new URL(url), stop.signal)
    if (!res.ok) throw new Error(res.status === 404 ? 'it does not have the file' : `it answered with ${res.status}`)
    const parts = []
    let size = 0
    for await (const part of res.body) {
      timer.refresh()
      if ((size += part.length) > most) throw new Error('the file is larger than it should be')
      parts.push(part)
      onData(size)
    }
    return Buffer.concat(parts)
  } catch (err) {
    const hasProxy = process.env.HTTPS_PROXY || process.env.https_proxy
    const hint = hasProxy && !process.env.NODE_USE_ENV_PROXY ? '. Behind a proxy, set NODE_USE_ENV_PROXY=1 (Node.js 24 or newer)' : ''
    throw new Error(`Could not download VPS Control from GitHub: ${err.cause?.message || err.cause?.code || err.message}${hint}`)
  } finally {
    clearTimeout(timer)
    onData(-1)
  }
}

// follow goes where GitHub sends it, but never from HTTPS to anything weaker. fetch would do that by itself.
async function follow(url, signal) {
  for (let count = 0; ; count++) {
    const res = await fetch(url, { signal, redirect: 'manual', headers: { 'accept-encoding': 'identity' } })
    const to = res.status >= 300 && res.status < 400 && res.headers.get('location')
    if (!to) return res
    await res.body?.cancel()
    if (count === MAX_REDIRECTS) throw new Error('it sends from one address to the next without an end')
    const next = new URL(to, url)
    if (next.protocol !== 'https:' && next.protocol !== url.protocol) throw new Error('it leads to an address without HTTPS')
    url = next
  }
}

function progress(total) {
  if (!process.stderr.isTTY) return undefined
  let last = -1
  return size => {
    const percent = Math.floor(size / total * 100)
    if (size < 0) process.stderr.write('\r\x1b[K')
    else if (percent !== last) process.stderr.write(`\r  Downloading VPS Control  ${last = percent}%`)
  }
}

async function run(program, args) {
  // Ctrl+C reaches the program as well, and it decides what to do.
  const signals = { SIGINT: () => {} }
  let child
  // Windows tells the program itself when its window closes, and could only kill it from here.
  if (process.platform !== 'win32') for (const signal of ['SIGTERM', 'SIGHUP']) signals[signal] = () => child?.kill(signal)
  for (const signal in signals) process.on(signal, signals[signal])
  try {
    return await new Promise((resolve, reject) => {
      child = spawn(program, args, { stdio: 'inherit' })
      child.on('error', reject)
      child.on('exit', (code, signal) => resolve(code ?? 128 + os.constants.signals[signal]))
    })
  } catch (err) {
    throw new Error(`Could not start ${program}: ${err.message}${blocked() ? `\n  ${blocked()}` : ''}`)
  } finally {
    for (const signal in signals) process.off(signal, signals[signal])
  }
}

// blocked explains the one reason that Windows itself does not name.
function blocked() {
  if (process.platform !== 'win32') return
  const reg = path.join(process.env.SystemRoot ?? 'C:\\Windows', 'System32', 'reg.exe')
  const { stdout } = spawnSync(reg, ['query', 'HKLM\\SYSTEM\\CurrentControlSet\\Control\\CI\\Policy', '/v', 'VerifiedAndReputablePolicyState'], { encoding: 'utf8' })
  if (/0x1\b/.test(stdout ?? '')) return 'Smart App Control is on. It blocks programs without a paid signature, and this is one. You find it in Windows Security, App & browser control'
}
