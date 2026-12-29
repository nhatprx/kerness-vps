import os from 'node:os'
import { statfs } from 'node:fs/promises'
import type { Db } from './db.ts'
import type { Guest } from './guest.ts'
import type { Hypervisor } from './hyperv.ts'
import type { EventRow, GuestMetrics, HistoryPoint, HostMetrics, SiteStatus, Snapshot, VmStatus } from './types.ts'

const POLL_MS = 4000
const PERSIST_MS = 30_000
const SITE_MS = 60_000
const errText = (e: unknown) => (e instanceof Error ? e.message : String(e))

interface AlertState { since: number; fired: boolean; message: string }

/** Turns raw conditions into alerts: fires once after `holdMs`, and reports recovery once. */
export class Alerts {
  private states = new Map<string, AlertState>()
  private notify: (kind: 'alert' | 'recovery', message: string) => void
  constructor(notify: (kind: 'alert' | 'recovery', message: string) => void) { this.notify = notify }

  check(key: string, bad: boolean, holdMs: number, message: string, now = Date.now()): void {
    const s = this.states.get(key)
    if (!bad) {
      this.states.delete(key)
      if (s?.fired) this.notify('recovery', `Đã ổn định: ${s.message}`)
      return
    }
    const state = s ?? { since: now, fired: false, message }
    if (!s) this.states.set(key, state)
    if (!state.fired && now - state.since >= holdMs) {
      state.fired = true
      state.message = message
      this.notify('alert', message)
    }
  }
  /** Forget matching conditions without announcing a recovery. */
  forget(match: (key: string) => boolean): void { for (const k of this.states.keys()) if (match(k)) this.states.delete(k) }
  active(): string[] { return [...this.states.values()].filter(s => s.fired).map(s => s.message) }
}

export async function sendTelegram(db: Db, text: string): Promise<void> {
  const token = db.get('telegramToken')
  const chatId = db.settings().telegramChatId
  if (!token || !chatId) throw new Error('Chưa cấu hình Telegram')
  let res: Response
  try {
    res = await fetch(`https://api.telegram.org/bot${token}/sendMessage`, {
      method: 'POST', headers: { 'content-type': 'application/json' },
      body: JSON.stringify({ chat_id: chatId, text }), signal: AbortSignal.timeout(10_000),
    })
  } catch { throw new Error('Không kết nối được tới Telegram') } // never surface the URL: it contains the token
  if (!res.ok) throw new Error(`Telegram từ chối (${res.status}). Kiểm tra token và chat ID.`)
}

export class Monitor {
  vm: VmStatus | null = null
  private vmError: string | null = null
  private guestData: GuestMetrics | null = null
  private guestError: string | null = null
  private hostData: HostMetrics = { cpu: 0, threads: os.cpus().length, memTotal: os.totalmem(), memUsed: 0, diskTotal: 0, diskFree: 0 }
  private cpuPrev = os.cpus()
  private sites = new Map<string, SiteStatus>()
  private samples: HistoryPoint[] = []
  private lastPersist = Date.now()
  private lastSites = 0
  private lastContainers = 0
  private lastPrune = 0
  private wasRunning = new Set<string>()
  private expectedDown = new Set<string>()
  private expectedOff = false
  private busy: string | null = null
  private lastEvent: EventRow | null = null
  private timer: NodeJS.Timeout | null = null
  private stopped = false
  private listeners = new Set<(s: Snapshot) => void>()
  readonly alerts: Alerts

  private db: Db
  private hv: Hypervisor
  private guest: Guest
  private demo: boolean
  private vmName: string

  constructor(db: Db, hv: Hypervisor, guest: Guest, vmName: string, demo: boolean) {
    this.db = db; this.hv = hv; this.guest = guest; this.vmName = vmName; this.demo = demo
    this.expectedOff = db.get('expectedOff') === '1'
    this.alerts = new Alerts((kind, message) => {
      this.event(kind, message, kind === 'recovery')
      if (!demo && db.get('telegramToken') && db.settings().telegramChatId) {
        sendTelegram(db, `${kind === 'alert' ? '🔴' : '🟢'} [${vmName}] ${message}`).catch(e => this.event('alert', `Không gửi được Telegram: ${errText(e)}`, false))
      }
    })
  }

  start(): void {
    const loop = async () => {
      await this.tick().catch(e => console.error('monitor:', e))
      if (!this.stopped) this.timer = setTimeout(loop, POLL_MS)
    }
    void loop()
  }
  stop(): void { this.stopped = true; if (this.timer) clearTimeout(this.timer) }

  subscribe(fn: (s: Snapshot) => void): () => void { this.listeners.add(fn); return () => this.listeners.delete(fn) }
  publish(): void { const s = this.snapshot(); for (const fn of this.listeners) fn(s) }

  event(kind: EventRow['kind'], message: string, ok: boolean): void {
    this.lastEvent = this.db.addEvent(kind, message, ok)
    this.publish()
  }

  snapshot(): Snapshot {
    return {
      ts: Date.now(), demo: this.demo, vmName: this.vmName, vm: this.vm, vmError: this.vmError, guest: this.guestData, guestError: this.guestError,
      host: this.hostData, sites: this.db.settings().sites.map(url => this.sites.get(url) ?? { url, ok: null, status: null, latencyMs: null, error: null, checkedAt: null }),
      activeAlerts: this.alerts.active(), busy: this.busy, lastEvent: this.lastEvent,
    }
  }

  /** Runs one VM-level operation at a time in the background; the outcome arrives as an event. */
  runVmAction(label: string, work: () => Promise<void>, after?: { off?: boolean }): boolean {
    if (this.busy) return false
    this.busy = label
    if (after?.off !== undefined) this.setExpectedOff(after.off)
    this.publish()
    void work().then(() => ({ ok: true, msg: label }), e => ({ ok: false, msg: `${label}: ${errText(e)}` })).then(async r => {
      await this.pollVm()
      this.busy = null
      // A failed shutdown leaves the VM running, so it is not expected to be off.
      if (!r.ok && this.vm?.state === 'Running') this.setExpectedOff(false)
      this.event('action', r.msg, r.ok)
    })
    return true
  }
  private setExpectedOff(off: boolean): void { this.expectedOff = off; this.db.set('expectedOff', off ? '1' : null) }

  expectContainer(name: string, down: boolean): void { if (down) this.expectedDown.add(name); else this.expectedDown.delete(name) }

  private async pollVm(): Promise<void> {
    try { this.vm = await this.hv.status(); this.vmError = null } catch (e) { this.vm = null; this.vmError = errText(e) }
    // Never show the last readings of a VM that is no longer running.
    if (this.vm && this.vm.state !== 'Running') { this.guestData = null; this.guestError = null }
  }

  private async pollHost(): Promise<void> {
    const now = os.cpus()
    let busy = 0, total = 0
    now.forEach((c, i) => {
      const p = this.cpuPrev[i]?.times ?? c.times
      const all = (t: typeof p) => t.user + t.nice + t.sys + t.idle + t.irq
      total += all(c.times) - all(p)
      busy += all(c.times) - all(p) - (c.times.idle - p.idle)
    })
    this.cpuPrev = now
    const fs = await statfs(import.meta.dirname).catch(() => null)
    this.hostData = {
      cpu: total > 0 ? (busy / total) * 100 : this.hostData.cpu, threads: now.length, memTotal: os.totalmem(), memUsed: os.totalmem() - os.freemem(),
      diskTotal: fs ? fs.blocks * fs.bsize : 0, diskFree: fs ? fs.bavail * fs.bsize : 0,
    }
  }

  async tick(): Promise<void> {
    await Promise.all([this.pollVm(), this.pollHost()])
    // Without Hyper-V access the guest is still worth trying over SSH.
    if (!this.vm || this.vm.state === 'Running') {
      try { this.guestData = await this.guest.metrics(); this.guestError = null } catch (e) { this.guestData = null; this.guestError = errText(e) }
    }
    const now = Date.now()
    this.record(now)
    this.evaluate()
    if (now - this.lastSites >= SITE_MS) { this.lastSites = now; void this.checkSites() }
    if (now - this.lastContainers >= PERSIST_MS && this.guestData) { this.lastContainers = now; void this.checkContainers() }
    if (now - this.lastPrune >= 3_600_000) { this.lastPrune = now; this.db.prune() }
    this.publish()
  }

  private record(ts: number): void {
    const g = this.guestData, h = this.hostData
    this.samples.push({
      ts, cpu: g?.cpu ?? null, mem: g ? (g.memUsed / g.memTotal) * 100 : null, disk: g ? (g.diskUsed / g.diskTotal) * 100 : null,
      rx: g?.rx ?? null, tx: g?.tx ?? null, hostCpu: h.cpu, hostMem: (h.memUsed / h.memTotal) * 100,
    })
    if (ts - this.lastPersist < PERSIST_MS) return
    const avg = (k: Exclude<keyof HistoryPoint, 'ts'>) => {
      const v = this.samples.map(s => s[k]).filter(x => x !== null)
      return v.length ? v.reduce((a, b) => a + b, 0) / v.length : null
    }
    this.db.addMetrics({ ts, cpu: avg('cpu'), mem: avg('mem'), disk: avg('disk'), rx: avg('rx'), tx: avg('tx'), hostCpu: avg('hostCpu'), hostMem: avg('hostMem') })
    this.samples = []
    this.lastPersist = ts
  }

  private evaluate(): void {
    const s = this.db.settings()
    const hold = s.sustainMinutes * 60_000
    const g = this.guestData
    const off = this.vm !== null && this.vm.state !== 'Running'
    this.alerts.check('vm-down', off && !this.expectedOff && !this.busy, 30_000, 'VPS đã dừng ngoài dự kiến')
    this.alerts.check('hyperv', this.vmError !== null, 60_000, `Không đọc được trạng thái Hyper-V: ${this.vmError}`)
    if (off) { this.alerts.forget(k => k.startsWith('guest-') || k.startsWith('container:')); return }
    this.alerts.check('guest-ssh', this.guestError !== null && !this.busy, 90_000, `Không kết nối được vào VPS: ${this.guestError}`)
    if (!g) return
    this.alerts.check('guest-cpu', g.cpu >= s.cpuPercent, hold, `CPU của VPS vượt ${s.cpuPercent}%`)
    this.alerts.check('guest-mem', (g.memUsed / g.memTotal) * 100 >= s.memPercent, hold, `RAM của VPS vượt ${s.memPercent}%`)
    this.alerts.check('guest-disk', (g.diskUsed / g.diskTotal) * 100 >= s.diskPercent, 60_000, `Ổ đĩa của VPS vượt ${s.diskPercent}%`)
  }

  private async checkContainers(): Promise<void> {
    let list
    try { list = await this.guest.containers(false) } catch { return } // Docker may simply not be installed
    const present = new Set(list.map(c => c.name))
    for (const c of list) {
      const running = c.state === 'running'
      if (running) { this.wasRunning.add(c.name); this.expectedDown.delete(c.name) }
      const unhealthy = running && c.status.includes('(unhealthy)')
      const died = !running && this.wasRunning.has(c.name) && !this.expectedDown.has(c.name)
      this.alerts.check(`container:${c.name}`, unhealthy || died, PERSIST_MS, `Container ${c.name} ${unhealthy ? 'không khỏe' : 'đã dừng'}`)
    }
    for (const n of this.wasRunning) if (!present.has(n)) { this.wasRunning.delete(n); this.alerts.forget(k => k === `container:${n}`) }
  }

  async checkSites(): Promise<void> {
    const urls = this.db.settings().sites
    await Promise.all(urls.map(async url => {
      const start = Date.now()
      let r: SiteStatus
      try {
        const res = await fetch(url, { signal: AbortSignal.timeout(10_000), headers: { 'user-agent': 'uptime-check' } })
        await res.body?.cancel()
        r = { url, ok: res.status < 400, status: res.status, latencyMs: Date.now() - start, error: null, checkedAt: Date.now() }
      } catch (e) {
        const cause = e instanceof Error && e.cause instanceof Error ? e.cause.message : errText(e)
        r = { url, ok: false, status: null, latencyMs: null, error: cause, checkedAt: Date.now() }
      }
      this.sites.set(url, r)
      this.alerts.check(`site:${url}`, !r.ok, SITE_MS - 5000, `${url} không truy cập được (${r.status ?? r.error})`)
    }))
    for (const u of this.sites.keys()) if (!urls.includes(u)) { this.sites.delete(u); this.alerts.forget(k => k === `site:${u}`) }
    this.publish()
  }
}
