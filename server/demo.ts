// Simulated VM used by `npm run demo` and the tests. Never touches Hyper-V or SSH.
import { randomUUID } from 'node:crypto'
import type { Db } from './db.ts'
import { checkContainer, checkService, type Guest, type TerminalHandle, type Verb } from './guest.ts'
import type { Hypervisor } from './hyperv.ts'
import type { Checkpoint, Container, GuestMetrics, PowerAction, Process, Service, VmConfig, VmState, VmStatus } from './types.ts'

const GB = 1024 ** 3
const wait = (ms: number) => new Promise(r => setTimeout(r, ms))
const wave = (t: number, period: number) => (Math.sin((t / period) * 2 * Math.PI) + 1) / 2

export class DemoVm implements Hypervisor, Guest {
  delay = 1200
  private state: VmState = 'Running'
  private bootAt = Date.now() - 12 * 86_400_000
  private config: VmConfig = { cpuCount: 8, memoryMB: 16384, dynamicMemory: false, autoStart: 'Start' }
  private cps: Checkpoint[] = [{ id: randomUUID(), name: 'Trước khi nâng cấp', createdAt: Date.now() - 3 * 86_400_000, parentId: null }]
  private conts: Container[] = [
    { id: 'a1', name: 'web-shop', image: 'shop:2.4', state: 'running', status: 'Up 12 days (healthy)', ports: '127.0.0.1:3000->3000/tcp', cpu: '4.21%', mem: '412MiB / 15.6GiB' },
    { id: 'a2', name: 'api', image: 'api:1.18', state: 'running', status: 'Up 12 days', ports: '127.0.0.1:4000->4000/tcp', cpu: '7.80%', mem: '655MiB / 15.6GiB' },
    { id: 'a3', name: 'postgres', image: 'postgres:17', state: 'running', status: 'Up 12 days', ports: '5432/tcp', cpu: '2.05%', mem: '1.21GiB / 15.6GiB' },
    { id: 'a4', name: 'old-worker', image: 'worker:0.9', state: 'exited', status: 'Exited (0) 5 days ago', ports: '', cpu: null, mem: null },
  ]
  private svcs: Service[] = [
    { name: 'docker.service', active: 'active', sub: 'running', description: 'Docker Application Container Engine' },
    { name: 'cloudflared.service', active: 'active', sub: 'running', description: 'cloudflared' },
    { name: 'ssh.service', active: 'active', sub: 'running', description: 'OpenBSD Secure Shell server' },
    { name: 'backup.service', active: 'failed', sub: 'failed', description: 'Nightly backup' },
  ]

  async status(): Promise<VmStatus> {
    const on = this.state === 'Running'
    return {
      name: 'demo-vps', state: this.state, uptimeSec: on ? Math.floor((Date.now() - this.bootAt) / 1000) : 0,
      cpuCount: this.config.cpuCount, hostCpuUsage: on ? 11 : 0,
      memoryAssigned: on ? this.config.memoryMB * 1024 ** 2 : 0, memoryStartup: this.config.memoryMB * 1024 ** 2,
      dynamicMemory: this.config.dynamicMemory, autoStart: this.config.autoStart, switchName: 'VPS-NAT', ips: on ? ['10.77.0.10'] : [],
    }
  }
  async power(a: PowerAction): Promise<void> {
    if (a === 'start') {
      if (this.state === 'Running') throw new Error('VM đang chạy')
      this.state = 'Starting'; await wait(this.delay); this.state = 'Running'; this.bootAt = Date.now()
    } else {
      if (this.state !== 'Running') throw new Error('VM không chạy')
      if (a !== 'turnoff') { this.state = 'Stopping'; await wait(this.delay) }
      this.state = 'Off'
      if (a === 'restart') { await wait(this.delay); this.state = 'Running'; this.bootAt = Date.now() }
    }
  }
  async checkpoints(): Promise<Checkpoint[]> { return [...this.cps] }
  async createCheckpoint(name: string): Promise<void> {
    await wait(this.delay)
    this.cps.push({ id: randomUUID(), name, createdAt: Date.now(), parentId: this.cps.at(-1)?.id ?? null })
  }
  async restoreCheckpoint(id: string): Promise<void> { this.find(id); await wait(this.delay); this.state = 'Off' }
  async deleteCheckpoint(id: string): Promise<void> { this.find(id); await wait(this.delay); this.cps = this.cps.filter(c => c.id !== id) }
  private find(id: string): void { if (!this.cps.some(c => c.id === id)) throw new Error('Không tìm thấy checkpoint.') }
  async configure(c: VmConfig): Promise<void> {
    if (this.state !== 'Off') throw new Error('Phải tắt VM trước khi đổi cấu hình.')
    this.config = { ...c }
  }

  private up(): void { if (this.state !== 'Running') throw new Error('SSH: không kết nối được') }
  async metrics(): Promise<GuestMetrics> {
    this.up()
    const t = Date.now()
    const memTotal = this.config.memoryMB * 1024 ** 2
    return {
      hostname: 'demo-vps', os: 'Ubuntu 24.04 LTS', cores: this.config.cpuCount,
      cpu: 14 + wave(t, 60_000) * 18 + Math.random() * 6, load: [1.2, 0.98, 0.91],
      memTotal, memUsed: memTotal * (0.44 + wave(t, 240_000) * 0.05), swapTotal: 4 * GB, swapUsed: 0.2 * GB,
      diskTotal: 200 * GB, diskUsed: 74 * GB, rx: 2e5 + wave(t, 45_000) * 9e5, tx: 5e5 + wave(t, 70_000) * 2.2e6,
      uptimeSec: Math.floor((t - this.bootAt) / 1000),
    }
  }
  async containers(): Promise<Container[]> { this.up(); return this.conts.map(c => ({ ...c })) }
  async containerAction(name: string, verb: Verb): Promise<void> {
    this.up()
    const c = this.conts.find(x => x.name === checkContainer(name))
    if (!c) throw new Error('No such container')
    await wait(this.delay / 3)
    Object.assign(c, verb === 'stop' ? { state: 'exited', status: 'Exited (0) 1 second ago', cpu: null, mem: null } : { state: 'running', status: 'Up 1 second', cpu: '0.10%', mem: '120MiB / 15.6GiB' })
  }
  async containerLogs(name: string): Promise<string> { this.up(); return this.logs(checkContainer(name)) }
  async services(): Promise<Service[]> { this.up(); return this.svcs.map(s => ({ ...s })) }
  async serviceAction(name: string, verb: Verb): Promise<void> {
    this.up()
    const s = this.svcs.find(x => x.name === checkService(name))
    if (!s) throw new Error('Unit not found')
    await wait(this.delay / 3)
    Object.assign(s, verb === 'stop' ? { active: 'inactive', sub: 'dead' } : { active: 'active', sub: 'running' })
  }
  async serviceLogs(name: string): Promise<string> { this.up(); return this.logs(checkService(name)) }
  private logs(name: string): string {
    return Array.from({ length: 40 }, (_, i) => `${new Date(Date.now() - (40 - i) * 7000).toISOString()} [${name}] GET /api/items/${i} 200 ${10 + (i * 7) % 40}ms`).join('\n')
  }
  async processes(): Promise<Process[]> {
    this.up()
    return [['1201', 'node', 7.8, 4.0], ['990', 'postgres', 2.1, 7.6], ['1188', 'node', 4.2, 2.5], ['640', 'dockerd', 0.8, 0.6]]
      .map(([pid, command, cpu, mem]) => ({ pid: Number(pid), user: 'demo', cpu: Number(cpu), mem: Number(mem), rss: Number(mem) * 1.6e8, command: String(command) }))
  }
  async terminal(_c: number, _r: number, onData: (d: Buffer) => void, onClose: () => void): Promise<TerminalHandle> {
    this.up()
    const prompt = '\x1b[32mdemo@demo-vps\x1b[0m:~$ '
    let line = ''
    setTimeout(() => onData(Buffer.from(`Terminal giả lập (demo). Gõ exit để thoát.\r\n${prompt}`)), 30)
    return {
      write: d => {
        for (const ch of d) {
          if (ch === '\r') {
            if (line.trim() === 'exit') return onClose()
            onData(Buffer.from(`\r\n${line ? `demo: ${line}\r\n` : ''}${prompt}`)); line = ''
          } else if (ch === '\x7f') { if (line) { line = line.slice(0, -1); onData(Buffer.from('\b \b')) } }
          else { line += ch; onData(Buffer.from(ch)) }
        }
      },
      resize: () => {}, close: () => {},
    }
  }
  close(): void {}
}

export function seedDemo(db: Db): void {
  const now = Date.now()
  for (let ts = now - 7 * 86_400_000; ts < now; ts += ts > now - 3_700_000 ? 30_000 : 600_000) {
    const down = ts > now - 2.1 * 86_400_000 && ts < now - 1.95 * 86_400_000
    const day = wave(ts, 86_400_000)
    const on = <T>(v: T) => (down ? null : v)
    db.addMetrics({
      ts, cpu: on(12 + day * 30 + Math.random() * 9), mem: on(42 + day * 12 + Math.random()), disk: on(35 + (2 * (ts - now + 6e8)) / 6e8),
      rx: on(2e5 + day * 1.2e6 * Math.random()), tx: on(5e5 + day * 3e6 * Math.random()), hostCpu: 9 + day * 22 + Math.random() * 7, hostMem: 61 + day * 8,
    })
  }
  db.saveSettings({ ...db.settings(), sites: [] })
}
