// The JSON that the server sends. The Go structs named after each type are the source.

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
export interface SiteStatus { url: string; ok: boolean | null; status: number | null; latencyMs: number | null; error: string | null; checkedAt: number | null }
/** `person` is empty for what happened by itself. */
export interface EventRow { id: number; ts: number; kind: 'action' | 'alert' | 'recovery' | 'auth'; message: string; ok: boolean; person: string }

/** Manage includes View. */
export type Right = 'view' | 'manage'
/** Who is signed in. `rights` are by project, and empty for the owner, who may do everything. */
export interface Me { name: string; isOwner: boolean; mustChoosePassword: boolean; rights: Record<string, Right> }
export interface Person { id: string; name: string; isOwner: boolean; isDisabled: boolean; isTemporary: boolean; rights: Record<string, Right>; devices: string[] }

export interface Snapshot {
  ts: number
  vmName: string
  guest: GuestMetrics | null
  guestError: string | null
  /** The computer that runs the VPS. null while its agent is not connected. */
  machine: Machine | null
  sites: SiteStatus[]
  activeAlerts: string[]
  lastEvent: EventRow | null
  /** A version that the VPS can be updated to, or ''. */
  newVersion: string
}

export interface HistoryPoint { ts: number; cpu: number | null; mem: number | null; disk: number | null; rx: number | null; tx: number | null }
export type HistoryRange = '1h' | '24h' | '7d'

export type Verb = 'start' | 'stop' | 'restart'

/** A project is one Incus instance with its own network. */
export interface Project {
  name: string
  state: 'running' | 'stopped' | 'other'
  /** What is being done to it right now, such as "Creating". No other action is accepted meanwhile. */
  busy: string | null
  image: string
  ip: string | null
  createdAt: number
  limits: ProjectLimits
  /** null while it is not running. */
  usage: ProjectUsage | null
  /** Whether it can reach Storage. */
  storage: boolean
  /** Whether it can use Agent Pool. */
  pool: boolean
}
export interface ProjectLimits { cpu: number; memoryGB: number; diskGB: number }
/** cpu is a percentage of the project's own limit. memory and disk are bytes. disk is null until it is known. */
export interface ProjectUsage { cpu: number; memory: number; disk: number | null }
export interface ProjectList {
  projects: Project[]
  /** What one project may be given at most, and the images it can start from. diskFreeGB is what the pool has left. All zero for members. */
  capacity: { cpu: number; memoryGB: number; diskGB: number; diskFreeGB: number }
  images: { id: string; label: string }[]
}

/** A domain name that leads to a port of a project, to a site, to Storage, or to Agent Pool. */
export interface Domain { name: string; project?: string; port?: number; site?: string; storage?: boolean; pool?: boolean }
export interface DomainState { domains: Domain[]; connected: boolean; error: string | null }

/** How the VPS uses the Cloudflare account of the owner. Asking for it does not ask Cloudflare. */
export interface CloudflareState {
  /** '' while it is not connected. */
  kind: '' | 'oauth' | 'token'
  /** There is an OAuth client. Without one, only an API token works. */
  canSignIn: boolean
  /** The ID of a client that the owner made, or ''. */
  ownClient: string
  since: number
  /** What is wrong, such as that Cloudflare ended the connection. `kind` stays as it was then. */
  error: string | null
  zones: CloudflareZone[]
  /** Where a token is made with the permissions filled in, for the account and for the person. */
  tokenPage: string
  userTokenPage: string
}
/** A domain at Cloudflare. Its status is 'active' once it can be used. */
export interface CloudflareZone { name: string; account: string; status: string }

/** What the owner decides about a static site. An empty command publishes the files as they are. */
export interface SiteConfig {
  name: string
  repository: string
  branch: string
  private: boolean
  command: string
  output: string
  singlePage: boolean
}
export interface Site extends SiteConfig {
  /** Only the names. The values never leave the VPS. */
  env: string[]
  /** The public half of the deploy key, for a private repository. */
  key: string
  /** The number of the deployment that visitors see, or 0. */
  live: number
  /** Why the VPS cannot look for new commits, or "". */
  error: string
  /** The newest first. */
  deployments: Deployment[]
}
export interface Deployment {
  number: number
  state: 'waiting' | 'building' | 'ready' | 'failed'
  commit: string
  message: string
  createdAt: number
  startedAt: number
  finishedAt: number
  error: string
  /** Its files are still on the VPS, so it can go live again. */
  kept: boolean
}

export type StorageRight = 'read' | 'write'
/** Rights by the name of the bucket. */
export type StorageRights = Record<string, StorageRight>
export interface Bucket { name: string; createdAt: number; bytes: number; objects: number; limitGB: number; origins: string[] }
export interface StorageKey { id: string; name: string; createdAt: number; rights: StorageRights }
export interface StorageState {
  buckets: Bucket[]
  keys: StorageKey[]
  /** How much can still be promised to buckets. */
  roomGB: number
  /** No app can write, because the disk is nearly full. */
  paused: boolean
  region: string
}

/** memUsed includes what the VPS holds. */
export interface Machine {
  cpu: number
  memTotal: number
  memUsed: number
  /** In degrees Celsius, and null when nobody knows. */
  temperature: number | null
  /** What is that warm. An agent from before 1.0.1 does not say it, and then it can be any sensor on the mainboard. */
  temperatureOf?: string
  /** Why there is none. */
  noTemperature?: string
  disks: { name: string; total: number; used: number }[]
}

/** The computer that runs the VPS, as told by its agent. */
export interface Host { connected: boolean; status: HostStatus | null }
export interface HostStatus {
  vmName: string
  cpu: number
  /** false: the VPS holds all its memory, and the host computer never gets any back. */
  dynamicMemory: boolean
  minGB: number
  maxGB: number
  /** Bytes that the VPS holds right now. */
  memoryAssigned: number
  hostCPU: number
  hostMemory: number
  /** The most that the agent accepts. */
  limitCPU: number
  limitMemoryGB: number
  /** An agent from before 1.0.0 does not say which system it runs on. That was always Windows. */
  os?: HostSystem
  /** The VPS always has all its memory, as on Linux and macOS, so minGB is maxGB. */
  fixedMemory?: boolean
  /** The computer is the VPS itself, without a virtual machine. */
  whole?: boolean
}
export type HostSystem = 'windows' | 'linux' | 'macos'
export interface HostConfig { cpu: number; minGB: number; maxGB: number }

/** Agent Pool on the VPS. It is `missing` when this version comes without it, and `incomplete` when the program that runs it could not be downloaded. */
export interface PoolState {
  condition: 'missing' | 'incomplete' | 'off' | 'starting' | 'running' | 'failed'
  /** The part that answers the devices runs. It does so by itself when there is an account, unless the owner turned it off. */
  proxy: boolean
  accounts: number
  /** The domain name for devices without vps-connect, or ''. */
  domain: string
}

export interface Device { name: string; person: string; ip: string; agent: boolean; current: boolean; online: boolean; lastSeen: number | null; createdAt: number }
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
export interface SettingsView extends Settings { hasTelegramToken: boolean }

/** offer is a newer version, and null when there is none. run is the last update, or the one going on. */
export interface UpdateState {
  /** "" in a build for development. */
  current: string
  offer: { version: string; notes: string } | null
  checkedAt: number | null
  error: string | null
  run: UpdateRun | null
  isRunning: boolean
  /** The programs on the host computer, which look for their new version themselves. null while nothing is known about them. */
  programs?: HostPrograms | null
}
export interface HostPrograms {
  isConnected: boolean
  /** '' for programs that are too old to say it, and for a build for development. */
  version: string
  /** They came with the part that can update them. */
  canUpdate: boolean
  run: UpdateRun | null
}
export interface UpdateRun {
  stage: 'starting' | 'downloading' | 'installing' | 'switching' | 'checking' | 'done' | 'refused' | 'undone'
  version: string
  from: string
  error?: string
  at: number
}

/** Auto-update IP. `name` is '' while it is off. */
export interface DynDNS {
  name: string
  ip: string
  error: string | null
}

export interface BackupSettings {
  /** HH:MM in `zone`, such as Asia/Tokyo. */
  time: string
  /** "" until it is known, see BackupsPage. The VPS uses its own until then. */
  zone: string
  snapshotDays: number
  copyDays: number
  /** 0 is no limit. */
  uploadMbit: number
}
/** A project, or a folder of the VPS itself. Times are 0 for never, and errors '' for none. */
export interface BackupItem {
  kind: 'project' | 'folder'
  name: string
  label: string
  /** false when only copies outside the VPS are left. */
  exists: boolean
  snapshots: number
  /** Space that only the snapshots take. null when it is not known. */
  snapshotSize: number | null
  lastSnapshot: number
  snapshotError: string
  copies: number
  lastCopy: number
  copySize: number
  copyError: string
}
export interface BackupPlace {
  endpoint: string
  region: string
  bucket: string
  folder: string
  /** The owner has the password. Nothing is copied before that. */
  confirmed: boolean
  /** The place had backups already. Nothing is copied before the owner restores them or starts new ones. */
  waiting?: boolean
  size: number
  /** 0 when a new check is due, as after deleting copies. `size` is 0 until the first one. */
  checkedAt: number
  error: string
  /** The copies are known. That takes a moment after a start of the VPS. */
  listed: boolean
}
export interface BackupState {
  settings: BackupSettings
  nextRun: number
  spaceFree: number
  spaceTotal: number
  items: BackupItem[]
  place: BackupPlace | null
  working: { what: string; done: number; total: number } | null
}
export interface BackupVersions {
  snapshots: { name: string; createdAt: number; automatic: boolean }[]
  copies: { id: string; createdAt: number; size: number }[]
}
