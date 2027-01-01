// The JSON that the server sends. The Go structs named after each type are the source.

export interface GuestMetrics {
  hostname: string
  os: string
  cpu: number
  cores: number
  load: number[]
  /** What the VPS has now. It can grow to `memCeiling`. */
  memTotal: number
  memUsed: number
  memCeiling: number
  /** The part of the last minute, in percent, in which nothing went on because RAM was missing. */
  memWaiting: number
  /** Programs that Linux ended since the start because RAM was missing. */
  oomKills: number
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
export interface Me {
  name: string
  isOwner: boolean
  mustChoosePassword: boolean
  rights: Record<string, Right>
  /** The address on the internet that this session belongs to, or '' on a connected device. */
  door: '' | Door['kind']
  /** null for the owner. */
  limits: Allowance | null
  /** null for the owner, and while nobody knows. */
  used: Allowance | null
  secondStep: boolean
}
export interface Person {
  id: string
  name: string
  isOwner: boolean
  isDisabled: boolean
  isTemporary: boolean
  rights: Record<string, Right>
  devices: string[]
  limits: Allowance | null
  /** Their own projects. */
  own: string[]
  /** The same for static sites. */
  siteRights: Record<string, Right>
  ownSites: string[]
  /** null for the owner. Missing from a server without functions. */
  functionLimits?: FunctionAllowance | null
  ownFunctions?: string[]
  secondStep: boolean
}
/** What the functions of a person may use, all together. They count for nothing else. */
export interface FunctionAllowance { count: number; cpu: number; memoryGB: number; diskGB: number }
/** The most that the own projects and sites of a person may use, all together. A site counts as a project, and with its disk. Without projects they only get what is shared with them. */
export interface Allowance { projects: number; cpu: number; memoryGB: number; diskGB: number }

/** The own addresses of the VPS on the internet. `base` is the main domain, or ''. */
export interface Addresses {
  base: string
  doors: Door[]
  /** From where the door of the owner opens. */
  allowed: AllowedAddress[]
  /** The public addresses of the network that the VPS is in, as text. '' while they are not known. */
  here: string
  /** The owner has set up the authenticator app. */
  secondStep: boolean
  /** The domains of the connected account. */
  zones: string[]
  /** The owner has not seen the first run yet. */
  isNew: boolean
}
export interface Door {
  kind: 'owner' | 'dev'
  /** The first part of the name. `name` is '' without a main domain. */
  label: string
  name: string
  isOn: boolean
  state: 'off' | 'needsSecondStep' | 'needsAddress' | 'connecting' | 'ready'
  error: string | null
}
/** `isHere`: the network of the VPS is in it. `isCurrent`: this browser came through it. `lastUsed` is null for never. */
export interface AllowedAddress { id: string; name: string; range: string; lastUsed: number | null; isHere: boolean; isCurrent: boolean }

/** A browser at the owner's address on the internet. It opens the dashboard only after the owner has approved it. Times are in milliseconds. */
export interface ApprovedBrowser { id: string; name: string; kind: string; approved: number; lastSeen: number; lastAddress: string; isCurrent: boolean }
/** The browser shows the same code. */
export interface WaitingBrowser { id: string; code: string; kind: string; address: string; at: number; until: number }
export interface BrowserList { approved: ApprovedBrowser[]; waiting: WaitingBrowser[] }

/** `left` counts the recovery codes. */
export interface SecondStep { isOn: boolean; left: number }
/** For the authenticator app. `uri` is what its QR code says. */
export interface AppSecret { secret: string; uri: string }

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
  /** How many browsers wait for the approval of the owner. */
  waitingBrowsers: number
}

export interface HistoryPoint { ts: number; cpu: number | null; mem: number | null; disk: number | null; rx: number | null; tx: number | null }
export type HistoryRange = '1h' | '24h' | '7d'

export type Verb = 'start' | 'stop' | 'restart'

/** A project is one Incus instance with its own network. In the dashboard it is an instance: a machine, or an app if something from GitHub runs in it. */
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
  /** The name of the person whose project it is, 'owner' for the owner, and '' when it is not told. */
  owner: string
  /** The name that it has or would get without a domain of its own, or '' without a main domain. */
  address: string
  /** An automatic name leads to it. Domains of its own are in DomainState. */
  isPublic: boolean
  publicPorts: { port: number; address: string; progress?: Progress }[]
  /** Whether the person who asks may publish it. */
  canPublish: boolean
  /** null for a machine without an app. */
  app: AppSummary | null
}
/** `state` is that of the newest deployment, or ''. `isDraft`: its setup was not finished, so nothing of it was built. */
export interface AppSummary { state: AppDeployment['state'] | ''; isLive: boolean; isDraft: boolean; port: number; error: string }
export interface ProjectLimits { cpu: number; memoryGB: number; diskGB: number }
/** cpu is a percentage of the project's own limit. memory and disk are bytes. disk is null until it is known. */
export interface ProjectUsage { cpu: number; memory: number; disk: number | null }
export interface ProjectList {
  projects: Project[]
  /** What one project may be given at most, and the images it can start from. diskFreeGB is what the pool has left. All zero for everybody but the owner. */
  /** `memoryGB` is the most that the VPS can have, and `memoryNowGB` what it has at this moment, or 0. */
  capacity: { cpu: number; memoryGB: number; memoryNowGB: number; diskGB: number; diskFreeGB: number }
  images: { id: string; label: string }[]
}

/** How far a new address is. There is none once it works. Only 'silent' and 'unchecked' may be opened: the app behind the first does not answer, and the VPS cannot look whether the second works. `problem` is for 'late'. */
export interface Progress { state: 'creating' | 'late' | 'silent' | 'unchecked'; problem?: string }
/** A domain name that leads to a port of a project, to a site, to Storage, to Agent Pool, or to the dashboard. `automatic` ones were not typed by anybody. */
export interface Domain { name: string; project?: string; port?: number; site?: string; function?: string; storage?: boolean; pool?: boolean; door?: Door['kind']; automatic?: 'main' | 'port'; progress?: Progress }
export interface DomainState { domains: Domain[]; connected: boolean; error: string | null }

/** A name in the Cloudflare account of a developer. */
export interface OwnDomain {
  name: string
  project: string
  port: number
  /** `off` is about the project. `unknown`: Cloudflare does not say, but it most likely works. */
  state: 'connected' | 'connecting' | 'off' | 'unknown' | 'failed'
  /** What is wrong, only for the person whose domain it is. */
  error: string
  progress?: Progress
}
/** The Cloudflare account of the developer who asks. */
export interface MyCloudflare {
  isConnected: boolean
  since: number
  error: string
  zones: CloudflareZone[]
  domains: OwnDomain[]
  /** Names that lead nowhere any more, while their records are still at Cloudflare. */
  leaving: string[]
  tokenPage: string
  userTokenPage: string
}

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

/** What people decide about a static site. An empty command publishes the files as they are. */
export interface SiteConfig {
  name: string
  repository: string
  branch: string
  private: boolean
  command: string
  output: string
  singlePage: boolean
  via?: Via
}
export interface Site extends SiteConfig {
  /** The name of the person whose site it is, as of a project. */
  owner: string
  /** Whether the person who asks may change and deploy it. Without that, the config, `key`, `env` and the commits are empty. */
  canManage: boolean
  canPublish: boolean
  /** What it counts for, at least 1. */
  diskGB: number
  /** The automatic name, as of a project. */
  address: string
  isPublic: boolean
  progress?: Progress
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
/** Another repository of an app. Its files go into this folder of the main one. */
/** How the VPS reads a repository: through its GitHub App, or with a deploy key or none. */
export type Via = '' | 'github'
/** What a person sees of the GitHub App of the VPS. */
export interface GitHubState {
  /** The owner has made the App. Without it, people type the names of repositories. */
  isReady: boolean
  name: string
  /** Where people choose what the App may read. */
  installPage: string
  /** The account that this person has connected. */
  account: { login: string; since: number; ended: boolean } | null
  /** Only for the owner. `missing` are addresses of the dashboard that GitHub does not send anybody back to. */
  app: { owner: string; page: string; since: number; people: number; missing: string[] } | null
  error: string | null
}
export interface Repository { name: string; private: boolean; branch: string; pushedAt: number }
export interface RepositoryPage { repositories: Repository[]; total: number; page: number; pages: number; isPartial: boolean }
export interface BranchList { main: string; names: string[]; isPartial: boolean }

export interface AppSource { repository: string; branch: string; private: boolean; folder: string; via?: Via }
/** What a project runs from GitHub. */
export interface AppConfig {
  repository: string
  branch: string
  private: boolean
  folder: string
  kind: 'auto' | 'railpack' | 'docker' | 'compose'
  /** What Railpack runs and with which version of the language, or '' for what it finds out. */
  buildCommand: string
  startCommand: string
  version: string
  port: number
  follow: boolean
  extra: AppSource[]
  via?: Via
  /** The setup is not finished: it is stored and has its deploy keys, but nothing is built. */
  draft?: boolean
}
/** The answer of POST /detect: what a repository has, before anything of it runs. */
export interface Detected {
  /** '' when nobody knows how to build it. A static one belongs to Sites. */
  kind: 'static' | 'railpack' | 'docker' | 'compose' | ''
  /** For people, for example "Next.js 15". */
  technology: string
  version: string
  /** What runs unless somebody says otherwise, or '' when only the build finds out. */
  buildCommand: string
  startCommand: string
  /** The folder of the finished website, only for a static one. */
  output: string
  /** 0 when it has none that is known. */
  port: number
  /** The names in .env.example. */
  variables: string[]
}
/** Without a repository there is no app, but there can be databases. */
export interface App extends AppConfig {
  /** Only the names. The values never leave the VPS. */
  env: string[]
  /** The names of those that come from databases. */
  added: string[]
  key: string
  /** In the order of `extra`, '' for a public one. */
  extraKeys: string[]
  /** The version that visitors see, or 0. */
  live: number
  error: string
  deployments: AppDeployment[]
  databases: Database[]
}
export interface AppDeployment {
  number: number
  /** Its own number, or that of an earlier one that starts again. */
  version: number
  state: 'waiting' | 'building' | 'starting' | 'ready' | 'failed'
  commit: string
  message: string
  createdAt: number
  startedAt: number
  finishedAt: number
  error: string
  kept: boolean
  /** How long visitors got no answer. null when nothing ran before. */
  waitedMs: number | null
}
export interface Database { kind: 'postgres' | 'mysql' | 'redis'; state: 'making' | 'running' | 'failed' | 'deleting'; error: string; createdAt: number }
export interface Deployment {
  number: number
  /** What its files take on the disk, in bytes. 0 for one that has none any more, or never had. */
  size: number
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

/** A key for an AI agent, without the key itself. `all` is for every project and site that the person may manage, and `projects` has the names of both. `usedAt` is 0 for never. */
export interface AgentKey { id: string; name: string; all: boolean; projects: string[]; mayCreate: boolean; mayReadGitHub: boolean; createdAt: number; until: number; usedAt: number }

/** When a function runs by itself. `zone` is like "Europe/Berlin", and `path` is what the function is called with. */
export interface Schedule { cron: string; zone: string; path: string }
/** With `code` it was typed in the dashboard, or else it comes from a repository. */
export interface FunctionConfig {
  runtime: 'node' | 'python'
  code?: string
  repository?: string
  branch?: string
  folder?: string
  private?: boolean
  via?: Via
  /** The file with the function, inside the folder. */
  entry: string
  memoryMB: number
  /** In seconds, for one run. */
  timeout: number
  /** How many runs may go on at the same time. */
  concurrency: number
  schedules: Schedule[]
}
/** `ms` is how long it took. */
export interface FunctionDeployment { number: number; at: number; state: 'deploying' | 'ready' | 'failed'; error: string; ms: number; /** Its code is still there, so it can answer again. */ isKept?: boolean }
/** `status` is that of the answer, or 0 when there was none. */
export interface FunctionRun { at: number; status: number; ms: number; error: string }
export interface FunctionInstance {
  name: string
  /** The name of the person, as of a project. */
  owner?: string
  config: FunctionConfig
  /** Of the newest deployment. */
  state: 'none' | 'deploying' | 'ready' | 'failed'
  /** The deployment that answers, or 0. */
  live: number
  /** The newest first, as the runs. */
  deployments: FunctionDeployment[]
  lastRuns: FunctionRun[]
  /** Where it is, or will be after Publish. '' without a main domain. */
  url: string
  isPublic: boolean
  progress?: Progress
  /** The public half of the deploy key, for a private repository without the GitHub App. */
  key?: string
  /** Why the VPS cannot look for new commits, or "". */
  error?: string
}
/** `limits` is null for the owner of the VPS. */
export interface FunctionList { functions: FunctionInstance[]; limits: FunctionAllowance | null; used: { count: number } }
