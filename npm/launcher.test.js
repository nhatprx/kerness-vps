import assert from 'node:assert/strict'
import { execSync, spawn } from 'node:child_process'
import crypto from 'node:crypto'
import { once } from 'node:events'
import fs from 'node:fs'
import http from 'node:http'
import os from 'node:os'
import path from 'node:path'
import { test } from 'node:test'
import { main, cacheFolder, fileFor } from './launcher.js'

const here = import.meta.dirname
const newKey = () => {
  const { publicKey, privateKey } = crypto.generateKeyPairSync('ed25519')
  return { pub: publicKey.export({ format: 'der', type: 'spki' }).subarray(12).toString('base64'), privateKey }
}
const ours = newKey()
const sign = (text, by) => crypto.sign(null, Buffer.from(text), by.privateKey).toString('base64')
const seal = (release, ...by) => { const text = JSON.stringify(release); return JSON.stringify({ release: text, signatures: (by.length ? by : [ours]).map(key => sign(text, key)) }) }

// A copy of Node.js stands in for the program. It is a real program on every system.
const program = fs.readFileSync(process.execPath)
const name = fileFor([], process)
const listed = (version, more = {}, content = program) =>
  ({ product: 'vps-control', version, notes: 'First', files: { [name]: { size: content.length, sha256: crypto.createHash('sha256').update(content).digest('hex') } }, ...more })

const isWindows = process.platform === 'win32'
const onlyUnix = { skip: isWindows && 'Windows has no such signals' }

async function github(t) {
  const gh = { asked: [], list: seal(listed('1.0.0')), program, redirects: 1 }
  const server = http.createServer((q, s) => {
    gh.asked.push(q.url)
    if (gh.down) return q.socket.destroy()
    if (gh.busy) return s.writeHead(503).end()
    const moved = Number(/^\/moved(\d+)$/.exec(q.url)?.[1] ?? (q.url === '/latest/download/release.json' ? 0 : NaN))
    if (moved < gh.redirects) return s.writeHead(302, { location: `/moved${moved + 1}` }).end()
    if (moved === gh.redirects) return gh.stops ? s.write(gh.list.slice(0, 9)) : s.end(gh.list)
    if (/^\/download\/v[\d.]+\/vps-/.test(q.url)) return s.end(gh.program)
    s.writeHead(404).end()
  })
  await new Promise(done => server.listen(0, '127.0.0.1', done))
  const folder = fs.mkdtempSync(path.join(os.tmpdir(), 'launcher-'))
  t.after(() => { server.closeAllConnections(); server.close(); fs.rmSync(folder, { recursive: true, force: true, maxRetries: 9, retryDelay: 200 }) })
  const base = `http://127.0.0.1:${server.address().port}`
  // bin.js looks for its own cache, so this is where it is for that one, too.
  const env = { ...process.env, VPS_RELEASES: base, LOCALAPPDATA: folder, XDG_CACHE_HOME: folder, HOME: folder }
  gh.cache = cacheFolder(env, process.platform, folder)
  gh.options = { keys: [ours.pub], base, cache: gh.cache }
  gh.exit = code => main(['-e', `process.exit(${code})`], gh.options)
  gh.file = version => path.join(gh.cache, version, name)
  // start runs the package as npx does, only with a key of ours. All of them run the same files, so nothing may write these
  // again: an empty bin.js, in the middle of a copy, ends with 0.
  const own = path.join(folder, 'package')
  fs.mkdirSync(own)
  for (const file of ['package.json', 'bin.js', 'launcher.js']) fs.copyFileSync(path.join(here, file), path.join(own, file))
  fs.writeFileSync(path.join(own, 'release.pub'), `${newKey().pub}\n${ours.pub}\n`)
  gh.start = script => {
    const child = spawn(process.execPath, [path.join(own, 'bin.js'), '-e', script], { env, cwd: folder })
    child.text = ''
    for (const out of [child.stdout, child.stderr]) out.on('data', data => { child.text += data })
    child.ended = once(child, 'close').then(([code]) => code)
    child.says = async what => {
      for (const until = Date.now() + 30_000; !child.text.includes(what); await new Promise(done => setTimeout(done, 20))) {
        assert.ok(child.exitCode === null && Date.now() < until, `no "${what}" in: ${child.text}`)
      }
    }
    return child
  }
  return gh
}
const downloads = gh => gh.asked.filter(url => url.startsWith('/download/')).length
// The launcher tells the person things on stderr.
const said = t => { const lines = []; t.mock.method(console, 'error', line => lines.push(line)); return lines }

test('runs, passes the exit code on, and downloads only once', async t => {
  const gh = await github(t)
  assert.equal(await gh.exit(7), 7)
  assert.equal(await gh.exit(0), 0)
  assert.equal(downloads(gh), 1)
  assert.deepEqual(fs.readdirSync(gh.cache).sort(), ['1.0.0', 'release.json'])
})
test('drops only the slash of the command', async t => {
  const gh = await github(t)
  assert.equal(await main(['/-e', 'process.exit(process.argv[1] === "/my key.conf" ? 5 : 6)', '--', '/my key.conf'], gh.options), 5)
})
test('works without a connection after the first time', async t => {
  const gh = await github(t)
  const lines = said(t)
  gh.down = true
  await assert.rejects(gh.exit(0), /Could not download/)
  gh.down = false
  await gh.exit(0)
  assert.deepEqual(lines, [])
  gh.down = true
  assert.equal(await gh.exit(3), 3)
  gh.down = false; gh.busy = true
  assert.equal(await gh.exit(4), 4)
  assert.match(lines[1], /503.*version 1\.0\.0 from the last time/)
})
test('a new version that does not arrive leaves the last one usable', async t => {
  const gh = await github(t)
  said(t)
  await gh.exit(0)
  gh.list = seal(listed('1.0.1')); gh.program = Buffer.from('evil')
  await assert.rejects(gh.exit(0), /exchanged/)
  gh.down = true
  assert.equal(await gh.exit(3), 3)
})
test('repairs a changed file in the cache', async t => {
  const gh = await github(t)
  await gh.exit(0)
  fs.rmSync(gh.file('1.0.0')) // Linux does not let a program change that has just run
  fs.writeFileSync(gh.file('1.0.0'), 'evil')
  assert.equal(await gh.exit(4), 4)
  assert.equal(downloads(gh), 2)
})
test('does not believe a changed list in the cache', async t => {
  const gh = await github(t)
  await gh.exit(0)
  fs.writeFileSync(path.join(gh.cache, 'release.json'), seal(listed('9.0.0'), newKey()))
  gh.down = true
  await assert.rejects(gh.exit(0), /Could not download/)
  gh.down = false
  assert.equal(await gh.exit(2), 2)
})
test('refuses what is not signed, exchanged, too long, older, or for something else', async t => {
  for (const [why, change] of [
    [/not signed/, gh => { gh.list = seal(listed('1.0.0'), newKey()) }],
    [/not signed/, gh => { gh.list = 'x' }],
    [/not signed/, gh => { gh.list = 'null' }],
    [/not signed/, gh => { gh.list = JSON.stringify({ release: JSON.stringify(listed('1.0.0')), signatures: [] }) }],
    [/not signed/, gh => { gh.list = gh.list.replace('First', 'Other') }],
    [/not signed/, gh => { const list = JSON.parse(gh.list); gh.list = JSON.stringify({ release: list.release, signature: list.signatures[0] }) }],
    [/not signed/, gh => { gh.list = seal(listed('1.0.0', { product: 'something else' })) }],
    [/not signed/, gh => { gh.list = seal(listed('../../x')) }],
    [/not signed/, gh => { gh.list = seal(listed('2026.12.29-1611')) }],
    [/not signed/, gh => { gh.list = seal(listed('1.0.1-dev.202612300800')) }],
    [/not signed/, gh => { gh.list = seal(listed('1.0.0', { files: null })) }],
    [/larger/, gh => { gh.list = seal(listed('1.0.0', { notes: 'x'.repeat(65 << 10) })) }],
    [/exchanged/, gh => { gh.program = Buffer.from('evil') }],
    [/larger/, gh => { gh.program = Buffer.concat([program, Buffer.from('x')]) }],
    [/damaged/, gh => { gh.list = seal(listed('1.0.0', { files: { [name]: { size: 1e12, sha256: 'x' } } })) }],
    [/offers version 0\.9\.9, which is older than 1\.0\.0/, gh => { gh.list = seal(listed('0.9.9')) }],
    [/no program for this computer \(vps-setup-/, gh => { gh.list = seal(listed('1.0.0', { files: {} })) }],
  ]) {
    const gh = await github(t); change(gh)
    await assert.rejects(gh.exit(0), why)
    assert.ok(!fs.existsSync(gh.cache))
  }
})
test('one signature for one key is enough, so the key can change', async t => {
  const next = newKey(), stranger = newKey()
  const accepts = async (keys, list) => {
    const gh = await github(t)
    gh.list = list
    return main(['-e', ''], { ...gh.options, keys: keys.map(key => key.pub) })
  }
  const both = seal(listed('1.0.0'), ours, next)
  for (const keys of [[ours], [next], [ours, next], [stranger, next]]) assert.equal(await accepts(keys, both), 0)
  assert.equal(await accepts([ours, next], seal(listed('1.0.0'), next)), 0)
  await assert.rejects(accepts([stranger], both), /not signed/)
  await assert.rejects(accepts([ours], seal(listed('1.0.0'), next)), /not signed/)
  // Something that this launcher does not know, next to a good one.
  const odd = JSON.parse(both)
  odd.signatures = [null, 7, 'x', odd.signatures[1]]
  assert.equal(await accepts([next], JSON.stringify(odd)), 0)
})
test('does not go back to an older version, and deletes the last one', async t => {
  const gh = await github(t)
  gh.list = seal(listed('1.9.0')); await gh.exit(0)
  gh.list = seal(listed('1.10.0')); assert.equal(await gh.exit(1), 1)
  // Windows can hold on to a program for a moment after its end. Then the next start deletes it.
  if (isWindows && fs.existsSync(path.join(gh.cache, '1.9.0'))) assert.equal(await gh.exit(1), 1)
  assert.deepEqual(fs.readdirSync(gh.cache).sort(), ['1.10.0', 'release.json'])
  gh.list = seal(listed('1.9.0'))
  await assert.rejects(gh.exit(0), /1\.9\.0, which is older than 1\.10\.0, the last one on this computer/)
  gh.list = seal(listed('1.10.1')); assert.equal(await gh.exit(2), 2)
  gh.list = seal(listed('2.0.0')); assert.equal(await gh.exit(3), 3)
  gh.list = seal(listed('1.99.99'))
  await assert.rejects(gh.exit(0), /older/)
})
test('leaves nothing behind after everything was removed', async t => {
  const gh = await github(t)
  const lines = said(t)
  assert.equal(await gh.exit(10), 0)
  assert.ok(!fs.existsSync(gh.cache))
  assert.deepEqual(lines, [])
})
test('names a file that it cannot delete, and that is no failure', { skip: process.getuid?.() === 0 && 'root can delete everything' }, async t => {
  const gh = await github(t)
  const lines = said(t)
  // Windows does not delete a program that runs. Elsewhere only the rights of the folder stop it.
  const other = gh.start('console.log("runs"); process.stdin.on("end", () => process.exit(0)).resume()')
  await other.says('runs')
  const folder = path.dirname(gh.file('1.0.0'))
  if (!isWindows) fs.chmodSync(folder, 0o500)
  try {
    assert.equal(await gh.exit(10), 0)
  } finally {
    if (!isWindows) fs.chmodSync(folder, 0o700)
  }
  assert.equal(lines.length, 1)
  assert.ok(lines[0].includes(gh.file('1.0.0')), lines[0])
  assert.deepEqual(fs.readdirSync(gh.cache), ['1.0.0']) // all the rest is gone
  other.stdin.end()
  assert.equal(await other.ended, 0)
  assert.equal(await gh.exit(10), 0)
  assert.ok(!fs.existsSync(gh.cache))
})
test('a new version starts while the last one still runs', async t => {
  const gh = await github(t)
  const other = gh.start('console.log("runs"); process.stdin.on("end", () => process.exit(0)).resume()')
  await other.says('runs')
  gh.list = seal(listed('1.0.1'))
  assert.equal(await gh.exit(6), 6)
  other.stdin.end()
  assert.equal(await other.ended, 0)
  await gh.exit(0)
  assert.deepEqual(fs.readdirSync(gh.cache).sort(), ['1.0.1', 'release.json'])
})
test('two at once', async t => {
  const gh = await github(t)
  const both = [1, 2].map(code => gh.start(`process.exit(${code})`))
  assert.deepEqual(await Promise.all(both.map(child => child.ended)), [1, 2], both.map(child => child.text).join())
  assert.deepEqual(fs.readdirSync(path.join(gh.cache, '1.0.0')), [name])
})
test('the command itself: output, exit code, and one line for an error', async t => {
  const gh = await github(t)
  const good = gh.start('console.log("hello"); process.exit(9)')
  assert.equal(await good.ended, 9)
  assert.equal(good.text, 'hello\n')
  gh.list = 'x'
  const bad = gh.start('')
  assert.equal(await bad.ended, 1)
  assert.equal(bad.text.trim(), 'The list of programs is not signed with the key of VPS Control, so it is refused')
})
test('passes SIGTERM and SIGHUP on, and leaves Ctrl+C to the program', onlyUnix, async t => {
  const gh = await github(t)
  for (const [signal, code] of [['SIGTERM', 41], ['SIGHUP', 42]]) {
    const child = gh.start(`process.on('${signal}', () => process.exit(${code})); setInterval(() => {}, 1000); console.log('runs')`)
    await child.says('runs')
    child.kill('SIGINT') // only to the launcher, which has to stay
    await new Promise(done => setTimeout(done, 300))
    assert.equal(child.exitCode, null)
    assert.equal(child.signalCode, null)
    child.kill(signal)
    assert.equal(await child.ended, code)
  }
  const child = gh.start(`console.log('runs'); setInterval(() => {}, 1000)`)
  await child.says('runs')
  child.kill('SIGTERM')
  assert.equal(await child.ended, 128 + 15)
})
test('says so when the program does not start', { skip: !isWindows && 'other systems take it for a script' }, async t => {
  const gh = await github(t)
  gh.program = Buffer.from('not a program')
  gh.list = seal(listed('1.0.0', {}, gh.program))
  await assert.rejects(gh.exit(0), /Could not start .*vps-setup-windows-amd64\.exe/)
  assert.equal(process.listenerCount('SIGINT'), 0)
})
test('follows five redirects, and gives up on more and on silence', async t => {
  const gh = await github(t)
  gh.redirects = 6
  await assert.rejects(gh.exit(0), /without an end/)
  gh.redirects = 5
  assert.equal(await gh.exit(3), 3)
  const silent = await github(t)
  silent.stops = true
  await assert.rejects(main([], { ...silent.options, stalled: 200 }), /stopped answering/)
})
test('asks GitHub over HTTPS, and never goes on without it', async t => {
  const before = process.env.VPS_RELEASES
  delete process.env.VPS_RELEASES
  t.after(() => { if (before !== undefined) process.env.VPS_RELEASES = before })
  const asked = []
  const cache = path.join(os.tmpdir(), 'launcher-never-made')
  for (const to of ['http://127.0.0.1:1/release.json', 'data:text/plain,x']) {
    t.mock.method(globalThis, 'fetch', async url => { asked.push(String(url)); return new Response(null, { status: 302, headers: { location: to } }) })
    await assert.rejects(main([], { cache }), /without HTTPS/)
  }
  assert.deepEqual(new Set(asked), new Set(['https://github.com/nhatprx/kerness-vps/releases/latest/download/release.json']))
})
test('names of files', () => {
  assert.equal(fileFor([], { platform: 'win32', arch: 'arm64' }), 'vps-setup-windows-amd64.exe')
  assert.equal(fileFor(['connect', 'x.conf'], { platform: 'win32', arch: 'arm64' }), 'vps-connect-windows-arm64.exe')
  assert.equal(fileFor(['connect', 'x.conf'], { platform: 'darwin', arch: 'arm64' }), 'vps-connect-darwin-arm64')
  assert.equal(fileFor(['disconnect'], { platform: 'linux', arch: 'arm64' }), 'vps-connect-linux-arm64')
  assert.equal(fileFor(['uninstall'], { platform: 'linux', arch: 'x64' }), 'vps-setup-linux-amd64')
  assert.throws(() => fileFor([], { platform: 'freebsd', arch: 'x64' }), /does not work/)
  assert.throws(() => fileFor([], { platform: 'linux', arch: 'ia32' }), /does not work/)
})
test('place of the cache', { skip: isWindows && 'the paths of others' }, () => {
  assert.equal(cacheFolder({}, 'darwin', '/Users/me'), '/Users/me/Library/Caches/vps-controller')
  assert.equal(cacheFolder({}, 'linux', '/home/me'), '/home/me/.cache/vps-controller')
  assert.equal(cacheFolder({ XDG_CACHE_HOME: '/c' }, 'linux', '/home/me'), '/c/vps-controller')
  assert.equal(cacheFolder({ XDG_CACHE_HOME: 'c' }, 'linux', '/home/me'), '/home/me/.cache/vps-controller')
})
test('place of the cache on Windows', { skip: !isWindows && 'the paths of others' }, () => {
  assert.equal(cacheFolder({ LOCALAPPDATA: 'D:\\x' }, 'win32', 'C:\\Users\\me'), 'D:\\x\\VPS Control')
  assert.equal(cacheFolder({}, 'win32', 'C:\\Users\\me'), 'C:\\Users\\me\\AppData\\Local\\VPS Control')
})
test('the package has only what it needs, and no code of others', () => {
  const [{ files }] = JSON.parse(execSync('npm pack --dry-run --json --ignore-scripts', { cwd: here, encoding: 'utf8', stdio: ['ignore', 'pipe', 'ignore'] }))
  assert.deepEqual(files.map(file => file.path).sort(), ['LICENSE', 'README.md', 'bin.js', 'launcher.js', 'package.json', 'release.pub'])
  const pack = JSON.parse(fs.readFileSync(path.join(here, 'package.json'), 'utf8'))
  for (const field of ['dependencies', 'optionalDependencies', 'peerDependencies', 'bundleDependencies']) assert.equal(pack[field], undefined)
  assert.deepEqual(Object.keys(pack.scripts), ['test']) // nothing that npm runs at an installation
  assert.equal(fs.readFileSync(path.join(here, 'LICENSE'), 'utf8'), fs.readFileSync(path.join(here, '..', 'LICENSE'), 'utf8'))
})
