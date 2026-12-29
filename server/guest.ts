import { readFileSync } from 'node:fs'
import { createHash } from 'node:crypto'
import ssh2, { type Client as SshClient, type ClientChannel } from 'ssh2'
import type { Container, GuestMetrics, Process, Service } from './types.ts'

export type Verb = 'start' | 'stop' | 'restart'
export interface TerminalHandle {
  write(data: string): void
  resize(cols: number, rows: number): void
  close(): void
}
export interface Guest {
  metrics(): Promise<GuestMetrics>
  containers(withStats: boolean): Promise<Container[]>
  containerAction(name: string, verb: Verb): Promise<void>
  containerLogs(name: string): Promise<string>
  services(): Promise<Service[]>
  serviceAction(name: string, verb: Verb): Promise<void>
  serviceLogs(name: string): Promise<string>
  processes(): Promise<Process[]>
  terminal(cols: number, rows: number, onData: (d: Buffer) => void, onClose: () => void): Promise<TerminalHandle>
  close(): void
}

const CONTAINER_NAME = /^[A-Za-z0-9][A-Za-z0-9_.-]{0,254}$/
const SERVICE_NAME = /^[A-Za-z0-9_][A-Za-z0-9@._:\\-]{0,254}\.service$/
export function checkContainer(name: string): string {
  if (!CONTAINER_NAME.test(name)) throw new Error('Tên container không hợp lệ')
  return name
}
export function checkService(name: string): string {
  if (!SERVICE_NAME.test(name)) throw new Error('Tên service không hợp lệ')
  return name
}

const METRICS_CMD = [
  'head -1 /proc/stat', 'cat /proc/meminfo', 'cat /proc/loadavg /proc/uptime', 'cat /proc/net/dev',
  'df -B1 -P / | tail -1', 'nproc', 'hostname', '(. /etc/os-release; echo "$PRETTY_NAME")',
].join('; echo "#--#"; ')

interface Counters { at: number; busy: number; total: number; rx: number; tx: number }

export function parseMetrics(raw: string, prev: Counters | null, at: number): { metrics: GuestMetrics; counters: Counters } {
  const [stat = '', meminfo = '', loadUp = '', net = '', df = '', cores = '', hostname = '', os = ''] = raw.split('#--#').map(s => s.trim())
  // user nice system idle iowait irq softirq steal (guest time is already inside user)
  const t = stat.split(/\s+/).slice(1, 9).map(Number)
  const total = t.reduce((a, b) => a + b, 0)
  const busy = total - (t[3] ?? 0) - (t[4] ?? 0)
  const mem = (key: string) => Number(new RegExp(`^${key}:\\s+(\\d+)`, 'm').exec(meminfo)?.[1] ?? 0) * 1024
  let rx = 0, tx = 0
  for (const line of net.split('\n')) {
    const m = /^\s*([^:\s]+):\s*(.+)$/.exec(line)
    // Skip loopback and container plumbing, otherwise Docker traffic is counted several times.
    if (!m || /^(lo|docker|br-|veth|tailscale|virbr|cni|flannel)/.test(m[1]!)) continue
    const f = m[2]!.trim().split(/\s+/).map(Number)
    rx += f[0] ?? 0
    tx += f[8] ?? 0
  }
  const [loadLine = '', upLine = ''] = loadUp.split('\n')
  const disk = df.split(/\s+/)
  const secs = prev ? (at - prev.at) / 1000 : 0
  const rate = (now: number, before: number) => (secs > 0 && now >= before ? (now - before) / secs : 0)
  const cpu = prev && total > prev.total ? ((busy - prev.busy) / (total - prev.total)) * 100 : 0
  return {
    counters: { at, busy, total, rx, tx },
    metrics: {
      hostname, os, cores: Number(cores) || 1,
      cpu: Math.min(100, Math.max(0, cpu)),
      load: loadLine.split(' ').slice(0, 3).map(Number),
      memTotal: mem('MemTotal'), memUsed: mem('MemTotal') - mem('MemAvailable'),
      swapTotal: mem('SwapTotal'), swapUsed: mem('SwapTotal') - mem('SwapFree'),
      diskTotal: Number(disk[1]) || 0, diskUsed: Number(disk[2]) || 0,
      rx: prev ? rate(rx, prev.rx) : 0, tx: prev ? rate(tx, prev.tx) : 0,
      uptimeSec: Math.floor(Number(upLine.split(' ')[0]) || 0),
    },
  }
}

export interface SshOptions {
  host(): string | null
  port: number
  user: string
  keyPath: string
  getHostKey(): string | null
  setHostKey(fingerprint: string): void
}

export class SshGuest implements Guest {
  private opts: SshOptions
  private conn: Promise<SshClient> | null = null
  private client: SshClient | null = null
  private counters: Counters | null = null

  constructor(opts: SshOptions) { this.opts = opts }

  private connect(): Promise<SshClient> {
    if (this.conn) return this.conn
    const attempt = new Promise<SshClient>((resolve, reject) => {
      const host = this.opts.host()
      if (!host) throw new Error('Chưa biết IP của VM. Hãy đặt ssh.host trong data/config.json.')
      const client = new ssh2.Client()
      let mismatch = false
      const drop = () => {
        if (this.conn === attempt) { this.conn = null; this.client = null; this.counters = null }
      }
      client.on('ready', () => { this.client = client; resolve(client) })
      client.on('error', e => {
        drop()
        reject(new Error(mismatch
          ? 'SSH host key của VPS đã thay đổi. Nếu bạn vừa cài lại VPS, vào Cài đặt để tin cậy khóa mới.'
          : `SSH: ${e.message}`))
      })
      client.on('close', () => { drop(); reject(new Error('Kết nối SSH đã đóng')) })
      client.connect({
        host, port: this.opts.port, username: this.opts.user, privateKey: readFileSync(this.opts.keyPath),
        readyTimeout: 8000, keepaliveInterval: 10_000, keepaliveCountMax: 3,
        // Trust the key on first use, then refuse any other.
        hostVerifier: (key: Buffer) => {
          const fp = 'SHA256:' + createHash('sha256').update(key).digest('base64').replace(/=+$/, '')
          const known = this.opts.getHostKey()
          if (known && known !== fp) { mismatch = true; return false }
          if (!known) this.opts.setHostKey(fp)
          return true
        },
      })
    })
    this.conn = attempt
    // Also covers synchronous failures (unknown IP, unreadable key).
    attempt.catch(() => { if (this.conn === attempt) this.conn = null })
    return attempt
  }

  private async exec(command: string, timeoutMs = 15_000): Promise<string> {
    const client = await this.connect()
    return new Promise((resolve, reject) => {
      const timer = setTimeout(() => { reject(new Error('Lệnh trong VPS chạy quá lâu')); client.end() }, timeoutMs)
      client.exec(`export LC_ALL=C; ${command}`, (err, ch) => {
        if (err) { clearTimeout(timer); return reject(err) }
        const out: Buffer[] = []
        let errText = ''
        ch.on('data', (d: Buffer) => out.push(d))
        ch.stderr.on('data', (d: Buffer) => { errText = (errText + d).slice(-2000) })
        ch.on('close', (code: number | null) => {
          clearTimeout(timer)
          if (code === 0) resolve(Buffer.concat(out).toString('utf8'))
          else reject(new Error(errText.trim() || `Lệnh thất bại (mã ${code})`))
        })
      })
    })
  }

  async metrics(): Promise<GuestMetrics> {
    const raw = await this.exec(METRICS_CMD)
    const { metrics, counters } = parseMetrics(raw, this.counters, Date.now())
    this.counters = counters
    return metrics
  }

  async containers(withStats: boolean): Promise<Container[]> {
    const lines = (s: string) => s.split('\n').filter(Boolean).map(l => JSON.parse(l) as Record<string, string>)
    const [ps, stats] = await Promise.all([
      this.exec(`docker ps -a --format '{{json .}}'`),
      withStats ? this.exec(`docker stats --no-stream --format '{{json .}}'`, 25_000).catch(() => '') : '',
    ])
    const byName = new Map(lines(stats).map(s => [s.Name, s]))
    return lines(ps).map(c => {
      const s = byName.get(c.Names!)
      return { id: c.ID!, name: c.Names!, image: c.Image!, state: c.State!, status: c.Status!, ports: c.Ports ?? '', cpu: s?.CPUPerc ?? null, mem: s?.MemUsage ?? null }
    })
  }
  async containerAction(name: string, verb: Verb): Promise<void> { await this.exec(`docker ${verb} '${checkContainer(name)}'`, 60_000) }
  containerLogs(name: string): Promise<string> { return this.exec(`docker logs --tail 400 --timestamps '${checkContainer(name)}' 2>&1`) }

  async services(): Promise<Service[]> {
    const raw = await this.exec('systemctl list-units --type=service --all --plain --no-legend --no-pager')
    return raw.split('\n').flatMap(line => {
      const m = /^\s*(\S+\.service)\s+(\S+)\s+(\S+)\s+(\S+)\s*(.*)$/.exec(line)
      return m && m[2] !== 'not-found' ? [{ name: m[1]!, active: m[3]!, sub: m[4]!, description: m[5]! }] : []
    })
  }
  async serviceAction(name: string, verb: Verb): Promise<void> { await this.exec(`sudo -n systemctl ${verb} '${checkService(name)}'`, 60_000) }
  serviceLogs(name: string): Promise<string> { return this.exec(`journalctl -u '${checkService(name)}' -n 400 --no-pager 2>&1`) }

  async processes(): Promise<Process[]> {
    const raw = await this.exec('ps -eo pid=,user:32=,pcpu=,pmem=,rss=,comm= --sort=-pcpu | head -25')
    return raw.split('\n').filter(l => l.trim()).map(l => {
      const [pid, user, cpu, mem, rss, ...cmd] = l.trim().split(/\s+/)
      return { pid: Number(pid), user: user!, cpu: Number(cpu), mem: Number(mem), rss: Number(rss) * 1024, command: cmd.join(' ') }
    })
  }

  async terminal(cols: number, rows: number, onData: (d: Buffer) => void, onClose: () => void): Promise<TerminalHandle> {
    const client = await this.connect()
    const ch = await new Promise<ClientChannel>((resolve, reject) =>
      client.shell({ term: 'xterm-256color', cols, rows }, (e, c) => (e ? reject(e) : resolve(c))))
    ch.on('data', onData)
    ch.stderr.on('data', onData)
    ch.on('close', onClose)
    return { write: d => { ch.write(d) }, resize: (c, r) => { ch.setWindow(r, c, 0, 0) }, close: () => { ch.end() } }
  }

  close(): void { this.client?.end(); this.conn = null; this.client = null }
}
