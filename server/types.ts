// Types shared by the server and the web UI.
export type VmState = 'Running' | 'Off' | 'Saved' | 'Paused' | 'Starting' | 'Stopping' | 'Saving' | 'Other'
export type AutoStart = 'Start' | 'StartIfRunning' | 'Nothing'

export interface VmStatus {
  name: string
  state: VmState
  uptimeSec: number
  cpuCount: number
  hostCpuUsage: number
  memoryAssigned: number
  memoryStartup: number
  dynamicMemory: boolean
  autoStart: AutoStart
  switchName: string
  ips: string[]
}

export interface VmConfig { cpuCount: number; memoryMB: number; dynamicMemory: boolean; autoStart: AutoStart }
export interface Checkpoint { id: string; name: string; createdAt: number; parentId: string | null }
export type PowerAction = 'start' | 'shutdown' | 'restart' | 'turnoff'

export interface GuestMetrics {
  hostname: string
  os: string
  cpu: number
  cores: number
  load: number[]
  memTotal: number
  memUsed: number
  swapTotal: number
  swapUsed: number
  diskTotal: number
  diskUsed: number
  rx: number
  tx: number
  uptimeSec: number
}
export interface HostMetrics { cpu: number; threads: number; memTotal: number; memUsed: number; diskTotal: number; diskFree: number }
export interface SiteStatus { url: string; ok: boolean | null; status: number | null; latencyMs: number | null; error: string | null; checkedAt: number | null }
export interface EventRow { id: number; ts: number; kind: 'action' | 'alert' | 'recovery' | 'auth'; message: string; ok: boolean }

export interface Snapshot {
  ts: number
  demo: boolean
  vmName: string
  vm: VmStatus | null
  vmError: string | null
  guest: GuestMetrics | null
  guestError: string | null
  host: HostMetrics
  sites: SiteStatus[]
  activeAlerts: string[]
  busy: string | null
  lastEvent: EventRow | null
}

export interface HistoryPoint { ts: number; cpu: number | null; mem: number | null; disk: number | null; rx: number | null; tx: number | null; hostCpu: number | null; hostMem: number | null }
export type HistoryRange = '1h' | '24h' | '7d'

export interface Container { id: string; name: string; image: string; state: string; status: string; ports: string; cpu: string | null; mem: string | null }
export interface Service { name: string; active: string; sub: string; description: string }
export interface Process { pid: number; user: string; cpu: number; mem: number; rss: number; command: string }

export interface Settings {
  cpuPercent: number
  memPercent: number
  diskPercent: number
  sustainMinutes: number
  telegramChatId: string
  sites: string[]
}
export interface SettingsView extends Settings { hasTelegramToken: boolean; hostKey: string | null }
