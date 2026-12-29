import { spawn, type ChildProcessWithoutNullStreams } from 'node:child_process'
import { createInterface } from 'node:readline'
import { join } from 'node:path'
import type { Checkpoint, PowerAction, VmConfig, VmState, VmStatus } from './types.ts'

export interface Hypervisor {
  status(): Promise<VmStatus>
  power(action: PowerAction): Promise<void>
  checkpoints(): Promise<Checkpoint[]>
  createCheckpoint(name: string): Promise<void>
  restoreCheckpoint(id: string): Promise<void>
  deleteCheckpoint(id: string): Promise<void>
  configure(config: VmConfig): Promise<void>
  close(): void
}

const MESSAGES: Record<string, string> = {
  VM_NOT_FOUND: 'Không tìm thấy VM. Kiểm tra lại vmName, hoặc tài khoản chạy dashboard chưa thuộc nhóm Hyper-V Administrators.',
  VM_NAME_NOT_UNIQUE: 'Có nhiều VM trùng tên.',
  VM_MUST_BE_OFF: 'Phải tắt VM trước khi đổi cấu hình.',
  CHECKPOINT_NOT_FOUND: 'Không tìm thấy checkpoint.',
}
function friendly(error: string): string {
  if (/required permission|authorization policy/i.test(error)) return 'Tài khoản chạy dashboard chưa có quyền Hyper-V. Xem mục cài đặt trong README.'
  return MESSAGES[error] ?? error
}

type Pending = { resolve(value: unknown): void; reject(error: Error): void; timer: NodeJS.Timeout }

/** One PowerShell process that answers requests in order. Restarts by itself after a crash or timeout. */
class Worker {
  private child: ChildProcessWithoutNullStreams | null = null
  private pending = new Map<number, Pending>()
  private nextId = 1
  private vmName: string

  constructor(vmName: string) { this.vmName = vmName }

  private ensure(): ChildProcessWithoutNullStreams {
    if (this.child) return this.child
    const child = spawn('powershell.exe', [
      '-NoLogo', '-NoProfile', '-NonInteractive', '-ExecutionPolicy', 'Bypass',
      '-File', join(import.meta.dirname, 'hyperv-worker.ps1'), '-VmName', this.vmName,
    ], { windowsHide: true })
    let stderr = ''
    child.stderr.on('data', d => { stderr = (stderr + d).slice(-2000) })
    child.stdin.on('error', () => {})
    createInterface({ input: child.stdout }).on('line', line => {
      let reply: { id: number; ok: boolean; result?: unknown; error?: string }
      try { reply = JSON.parse(line) } catch { return }
      const p = this.pending.get(reply.id)
      if (!p) return
      this.pending.delete(reply.id)
      clearTimeout(p.timer)
      if (reply.ok) p.resolve(reply.result)
      else p.reject(new Error(friendly(reply.error ?? 'Lỗi Hyper-V')))
    })
    const down = (reason: string) => {
      if (this.child !== child) return
      this.child = null
      for (const p of this.pending.values()) { clearTimeout(p.timer); p.reject(new Error(reason)) }
      this.pending.clear()
    }
    child.on('error', e => down(e.message))
    child.on('exit', () => down(stderr.trim() || 'Tiến trình PowerShell đã dừng'))
    this.child = child
    return child
  }

  call<T>(action: string, args: object = {}, timeoutMs = 20_000): Promise<T> {
    const child = this.ensure()
    const id = this.nextId++
    return new Promise<T>((resolve, reject) => {
      const timer = setTimeout(() => {
        this.pending.delete(id)
        reject(new Error('Hyper-V không phản hồi (quá thời gian chờ)'))
        child.kill()
      }, timeoutMs)
      this.pending.set(id, { resolve: resolve as (v: unknown) => void, reject, timer })
      child.stdin.write(JSON.stringify({ id, action, args }) + '\n')
    })
  }
  close(): void { this.child?.kill() }
}

const KNOWN: VmState[] = ['Running', 'Off', 'Saved', 'Paused', 'Starting', 'Stopping', 'Saving']
const ACTION_TIMEOUT = 10 * 60_000

export class HyperV implements Hypervisor {
  // Separate workers so a slow shutdown never blocks status updates.
  private reader: Worker
  private actor: Worker

  constructor(vmName: string) {
    this.reader = new Worker(vmName)
    this.actor = new Worker(vmName)
  }
  async status(): Promise<VmStatus> {
    const s = await this.reader.call<VmStatus>('status')
    return { ...s, state: KNOWN.includes(s.state) ? s.state : 'Other', ips: s.ips ?? [] }
  }
  async power(action: PowerAction): Promise<void> { await this.actor.call(action, {}, ACTION_TIMEOUT) }
  async checkpoints(): Promise<Checkpoint[]> { return (await this.reader.call<Checkpoint[] | null>('checkpoints')) ?? [] }
  async createCheckpoint(name: string): Promise<void> { await this.actor.call('checkpoint-create', { name }, ACTION_TIMEOUT) }
  async restoreCheckpoint(id: string): Promise<void> { await this.actor.call('checkpoint-restore', { id }, ACTION_TIMEOUT) }
  async deleteCheckpoint(id: string): Promise<void> { await this.actor.call('checkpoint-delete', { id }, ACTION_TIMEOUT) }
  async configure(config: VmConfig): Promise<void> { await this.actor.call('configure', config, 60_000) }
  close(): void { this.reader.close(); this.actor.close() }
}
