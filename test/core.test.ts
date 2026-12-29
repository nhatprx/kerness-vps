import { test } from 'node:test'
import assert from 'node:assert/strict'
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { generateKeyPairSync } from 'node:crypto'
import ssh2 from 'ssh2'
import { hashPassword, verifyPassword } from '../server/config.ts'
import { Db } from '../server/db.ts'
import { SshGuest, parseMetrics } from '../server/guest.ts'
import { HyperV } from '../server/hyperv.ts'
import { Alerts } from '../server/monitor.ts'

const sample = (user: number, idle: number, rx: number) => [
  `cpu  ${user} 0 0 ${idle} 0 0 0 0 0 0`,
  'MemTotal:       1000 kB\nMemFree:         100 kB\nMemAvailable:    600 kB\nSwapTotal:       200 kB\nSwapFree:        150 kB',
  '0.50 0.40 0.30 1/200 999\n3600.55 7000.00',
  `Inter-|   Receive\n face |bytes\n    lo: 999 0 0 0 0 0 0 0 999 0\n  eth0: ${rx} 0 0 0 0 0 0 0 500 0 0 0 0 0 0 0\ndocker0: 999 0 0 0 0 0 0 0 999 0`,
  '/dev/sda1 1000 250 750 25% /', '4', 'vps', 'Ubuntu 24.04 LTS',
].join('\n#--#\n')

test('password hashing', () => {
  const h = hashPassword('correct horse')
  assert.ok(verifyPassword('correct horse', h) && !verifyPassword('wrong', h) && !verifyPassword('', ''))
})

test('guest metrics are parsed and rates come from deltas', () => {
  const a = parseMetrics(sample(100, 100, 1000), null, 0)
  const { metrics: m } = parseMetrics(sample(125, 175, 5000), a.counters, 2000)
  assert.equal(m.cpu, 25)
  assert.equal(m.memUsed, 400 * 1024)
  assert.equal(m.swapUsed, 50 * 1024)
  assert.equal(m.rx, 2000)
  assert.deepEqual([m.diskTotal, m.diskUsed, m.cores, m.uptimeSec, m.hostname], [1000, 250, 4, 3600, 'vps'])
})

test('alerts fire once after the hold time and report recovery once', () => {
  const log: string[] = []
  const a = new Alerts((k, m) => log.push(`${k}:${m}`))
  a.check('x', true, 1000, 'cpu', 0); a.check('x', true, 1000, 'cpu', 500)
  assert.deepEqual(log, [])
  a.check('x', true, 1000, 'cpu', 1000); a.check('x', true, 1000, 'cpu', 2000)
  a.check('x', false, 1000, 'cpu', 3000); a.check('x', false, 1000, 'cpu', 4000)
  assert.deepEqual(log, ['alert:cpu', 'recovery:Đã ổn định: cpu'])
})

test('history keeps downtime as gaps', () => {
  const db = new Db(':memory:')
  const now = 1_800_000_000_000
  db.addMetrics({ ts: now - 60_000, cpu: 50, mem: null, disk: null, rx: null, tx: null, hostCpu: 5, hostMem: 5 })
  const h = db.history('1h', now)
  assert.equal(h.length, 120)
  assert.equal(h.filter(p => p.cpu === 50).length, 1)
  assert.equal(h.filter(p => p.cpu === null).length, 119)
})

test('ssh: runs commands, reports failures, pins the host key', async () => {
  const pem = () => generateKeyPairSync('rsa', { modulusLength: 2048 }).privateKey.export({ type: 'pkcs1', format: 'pem' }) as string
  const dir = mkdtempSync(join(tmpdir(), 'vpsc-'))
  const keyPath = join(dir, 'key')
  writeFileSync(keyPath, pem())
  const serve = (hostKey: string, port = 0) => new Promise<{ port: number; close(): void }>(done => {
    const clients = new Set<{ end(): void }>()
    const srv = new ssh2.Server({ hostKeys: [hostKey] }, c => {
      clients.add(c)
      c.on('error', () => {})
      c.on('authentication', x => (x.method === 'publickey' ? x.accept() : x.reject()))
      c.on('ready', () => c.on('session', accept => accept().on('exec', (ok, _no, info) => {
        const ch = ok()
        if (info.command.includes('/proc/stat')) { ch.write(sample(1, 1, 1)); ch.exit(0) } else { ch.stderr.write('permission denied'); ch.exit(1) }
        ch.end()
      })))
    }).listen(port, '127.0.0.1', () => done({ port: (srv.address() as { port: number }).port, close: () => { for (const c of clients) c.end(); srv.close() } }))
  })
  let pinned: string | null = null
  const first = await serve(pem())
  const guest = new SshGuest({ host: () => '127.0.0.1', port: first.port, user: 'u', keyPath, getHostKey: () => pinned, setHostKey: k => { pinned = k } })
  assert.equal((await guest.metrics()).hostname, 'vps')
  assert.match(pinned!, /^SHA256:/)
  await assert.rejects(guest.containerAction('web', 'stop'), /permission denied/)
  await assert.rejects(guest.containerAction("a'b", 'stop'), /không hợp lệ/)
  guest.close(); first.close()
  const second = await serve(pem(), first.port)
  await assert.rejects(guest.metrics(), /host key/)
  guest.close(); second.close()
  rmSync(dir, { recursive: true, force: true })
})

test('hyper-v worker maps each action to the right cmdlet', { skip: process.platform !== 'win32' }, async () => {
  const dir = mkdtempSync(join(tmpdir(), 'vpsc-'))
  mkdirSync(join(dir, 'Hyper-V'))
  // A stand-in Hyper-V module that records calls, so the real one is never loaded.
  writeFileSync(join(dir, 'Hyper-V', 'Hyper-V.psm1'), `
$log = '${join(dir, 'calls.txt')}'
function Get-State { if (Test-Path "$log.off") { 'Off' } else { 'Running' } }
function Get-VM { foreach ($n in 'web','web2') { [pscustomobject]@{ Name=$n; State=(Get-State); Uptime=[TimeSpan]::FromSeconds(90); ProcessorCount=4; CPUUsage=3; MemoryAssigned=2GB; MemoryStartup=2GB; MemoryMinimum=512MB; DynamicMemoryEnabled=$false; AutomaticStartAction='Start'; NetworkAdapters=@([pscustomobject]@{SwitchName='nat'; IPAddresses=@('10.0.0.2')}) } } }
function Get-VMSnapshot { param($VM) [pscustomobject]@{ Id=[guid]'11111111-1111-1111-1111-111111111111'; Name=('Tr' + [char]0x01B0 + [char]0x1EDB + 'c'); CreationTime=[DateTime]'2026-01-01'; ParentSnapshotId=$null } }
function Write-Call($t) { Add-Content -Encoding UTF8 $log $t }
function Start-VM { param($VM) Write-Call "start $($VM.Name)" }
function Stop-VM { param($VM,[switch]$Force,[switch]$TurnOff) Write-Call "stop $($VM.Name) turnoff=$TurnOff" }
function Restart-VM { param($VM,$Type,[switch]$Force) Write-Call "restart $($VM.Name) $Type" }
function Checkpoint-VM { param($VM,$SnapshotName) Write-Call "checkpoint $($VM.Name) $SnapshotName" }
function Restore-VMSnapshot { [CmdletBinding(SupportsShouldProcess)] param($VMSnapshot) Write-Call "restore $($VMSnapshot.Id)" }
function Remove-VMSnapshot { [CmdletBinding(SupportsShouldProcess)] param($VMSnapshot) Write-Call "remove $($VMSnapshot.Id)" }
function Set-VMProcessor { param($VM,$Count) Write-Call "cpu $Count" }
function Set-VMMemory { param($VM,$DynamicMemoryEnabled,$StartupBytes,$MinimumBytes,$MaximumBytes) Write-Call "mem $DynamicMemoryEnabled $StartupBytes" }
function Set-VM { param($VM,$AutomaticStartAction) Write-Call "auto $AutomaticStartAction" }
Export-ModuleMember -Function *-VM*
`)
  const old = process.env.PSModulePath
  process.env.PSModulePath = `${dir};${process.env.SystemRoot}\\System32\\WindowsPowerShell\\v1.0\\Modules`
  const hv = new HyperV('web')
  const missing = new HyperV('w*b')
  try {
    const s = await hv.status()
    assert.deepEqual([s.name, s.state, s.uptimeSec, s.ips], ['web', 'Running', 90, ['10.0.0.2']])
    const cps = await hv.checkpoints()
    assert.equal(cps.length, 1)
    assert.equal(cps[0]!.name, 'Trước')
    await hv.power('start'); await hv.power('shutdown'); await hv.power('turnoff'); await hv.power('restart')
    await hv.createCheckpoint('Bản "1"; $(Stop-Computer)')
    await hv.restoreCheckpoint(cps[0]!.id); await hv.deleteCheckpoint(cps[0]!.id)
    const cfg = { cpuCount: 6, memoryMB: 4096, dynamicMemory: false, autoStart: 'Start' as const }
    await assert.rejects(hv.configure(cfg), /tắt VM/)
    writeFileSync(join(dir, 'calls.txt.off'), '')
    await hv.configure(cfg)
    await assert.rejects(hv.restoreCheckpoint('nope'), /checkpoint/)
    await assert.rejects(missing.status(), /Không tìm thấy VM/) // wildcards must not match
    const { readFileSync } = await import('node:fs')
    assert.deepEqual(readFileSync(join(dir, 'calls.txt'), 'utf8').replace(/^\uFEFF/, '').trim().split(/\r?\n/), [
      'start web', 'stop web turnoff=False', 'stop web turnoff=True', 'restart web Reboot', 'checkpoint web Bản "1"; $(Stop-Computer)',
      'restore 11111111-1111-1111-1111-111111111111', 'remove 11111111-1111-1111-1111-111111111111', 'cpu 6', 'mem False 4294967296', 'auto Start',
    ])
  } finally {
    process.env.PSModulePath = old
    hv.close(); missing.close()
    await new Promise(r => setTimeout(r, 300))
    rmSync(dir, { recursive: true, force: true })
  }
})
