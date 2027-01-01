import type {
  Addresses, AgentKey, App, BackupState, BackupVersions, BrowserList, Bucket, CloudflareState, Container, Device, DomainState, DynDNS, EventRow, FunctionInstance, FunctionList, GitHubState, HistoryPoint, Host, Me, MyCloudflare, Person, PoolState, Process, Project, ProjectList, Service,
  SettingsView, Site, Snapshot, StorageState, UpdateState,
} from '../src/types.ts'
import type { InnerContainer, InstanceHealth, InstanceSummary, StatsRange, StatsReport, VpsStatsReport } from '../src/stats.ts'
import type { Answers } from './server.ts'

const GB = 1024 ** 3
export const NOW = new Date(2026, 11, 29, 14, 5).getTime()
const HOUR = 3_600_000

export const owner: Me = { name: 'admin', isOwner: true, mustChoosePassword: false, rights: {}, door: '', limits: null, used: null, secondStep: true }
const nothing = { projects: 0, cpu: 0, memoryGB: 0, diskGB: 0 }
/** Somebody who only works on what the owner shares. */
export const member: Me = { name: 'lan', isOwner: false, mustChoosePassword: false, rights: { shop: 'manage', blog: 'view' }, door: '', limits: nothing, used: nothing, secondStep: false }
/** A developer at dev.example.com, with one project of their own and one that the owner shares. */
export const developer: Me = {
  name: 'dana', isOwner: false, mustChoosePassword: false, rights: { api: 'manage', shop: 'manage' }, door: 'dev', secondStep: true,
  limits: { projects: 3, cpu: 4, memoryGB: 4, diskGB: 60 }, used: { projects: 1, cpu: 1, memoryGB: 1, diskGB: 10 },
}

const events: EventRow[] = [
  { id: 3, ts: NOW, kind: 'action', message: 'Restarted shop', ok: true, person: 'admin' },
  { id: 2, ts: NOW - HOUR, kind: 'alert', message: 'The disk is 91% full', ok: false, person: '' },
  { id: 1, ts: NOW - 2 * HOUR, kind: 'auth', message: 'Wrong password', ok: false, person: 'lan' },
]

export const snapshot: Snapshot = {
  ts: NOW, vmName: 'home-vps', guestError: null,
  guest: {
    hostname: 'vps', os: 'Ubuntu 26.04 LTS', cpu: 12.5, cores: 4, load: [0.5, 0.4, 0.3], memTotal: 8 * GB, memUsed: 3 * GB, memCeiling: 8 * GB, memWaiting: 0, oomKills: 0, swapTotal: 0, swapUsed: 0,
    diskTotal: 100 * GB, diskUsed: 40 * GB, rx: 2048, tx: 1024, uptimeSec: 90_000,
  },
  machine: { cpu: 20, memTotal: 32 * GB, memUsed: 16 * GB, temperature: 47, temperatureOf: 'cpu', disks: [{ name: 'C:', total: 500 * GB, used: 480 * GB }] },
  sites: [
    { url: 'https://shop.example.com', ok: true, status: 200, latencyMs: 35, error: null, checkedAt: NOW },
    { url: 'https://blog.example.com', ok: false, status: 502, latencyMs: null, error: null, checkedAt: NOW },
    { url: 'https://new.example.com', ok: null, status: null, latencyMs: null, error: null, checkedAt: null },
  ],
  activeAlerts: ['The disk is 91% full'], lastEvent: events[0]!, newVersion: '1.2.0', waitingBrowsers: 0,
}

const project = (name: string, more: Partial<Project>): Project => ({
  name, state: 'running', busy: null, image: 'ubuntu/26.04', ip: '10.10.0.2', createdAt: NOW, limits: { cpu: 2, memoryGB: 2, diskGB: 20 },
  usage: { cpu: 10, memory: GB, disk: null }, storage: false, pool: false,
  owner: 'owner', address: `${name}.example.com`, isPublic: false, publicPorts: [], canPublish: true, app: null, ...more,
})
export const projects: ProjectList = {
  projects: [
    project('shop', { storage: true, pool: true, app: { state: 'failed', isLive: true, isDraft: false, port: 3000, error: '' } }),
    project('blog', { state: 'stopped', ip: null, usage: null }),
    project('new', { state: 'other', busy: 'Creating', ip: null, usage: null, image: 'gone/1' }),
  ],
  capacity: { cpu: 4, memoryGB: 8, memoryNowGB: 7.8, diskGB: 50, diskFreeGB: 45 }, images: [{ id: 'ubuntu/26.04', label: 'Ubuntu 26.04' }, { id: 'debian/13', label: 'Debian 13' }],
}
/** What the developer gets. */
export const ownProjects: ProjectList = {
  projects: [
    project('api', { owner: 'dana', limits: { cpu: 1, memoryGB: 1, diskGB: 10 }, isPublic: true, publicPorts: [{ port: 3000, address: 'api.example.com' }, { port: 8080, address: 'api-8080.example.com' }] }),
    project('shop', { owner: '', canPublish: true, usage: null, state: 'stopped', ip: null }),
  ],
  capacity: { cpu: 0, memoryGB: 0, memoryNowGB: 0, diskGB: 0, diskFreeGB: 0 }, images: projects.images,
}
/** Sites as a developer gets them: one of their own, and one that they may only look at. */
export const developerSites = (): Site[] => {
  const [docs, plain] = sites as [Site, Site]
  return [
    { ...docs, name: 'notes', owner: 'dana', address: 'notes.example.com', isPublic: false, diskGB: 2 },
    { ...plain, owner: '', canManage: false, canPublish: false, repository: '', branch: '', error: '', env: [], live: 2, isPublic: true,
      deployments: [{ ...docs.deployments[1]!, commit: '', message: '' }] },
  ]
}
const domains: DomainState = {
  connected: true, error: null,
  domains: [
    { name: 'shop.example.com', project: 'shop', port: 3000 }, { name: 'old.example.com', project: 'gone', port: 80 },
    { name: 'docs.example.com', site: 'docs' }, { name: 'lost.example.com', site: 'gone' }, { name: 'files.example.com', storage: true }, { name: 'agents.example.com', pool: true },
    { name: 'vps.example.com', door: 'owner' }, { name: 'dev.example.com', door: 'dev' },
  ],
}
export const cloudflare: CloudflareState = {
  kind: 'oauth', canSignIn: true, ownClient: '', since: NOW, error: null,
  zones: [{ name: 'example.com', account: 'Home', status: 'active' }, { name: 'example.org', account: 'Home', status: 'active' }, { name: 'new.example', account: 'Work', status: 'pending' }],
  tokenPage: 'https://dash.cloudflare.com/?to=/:account/api-tokens&name=VPS%20Control', userTokenPage: 'https://dash.cloudflare.com/profile/api-tokens?name=VPS%20Control',
}
/** Before the owner connected it, and while there is no OAuth client. */
export const noCloudflare: CloudflareState = { ...cloudflare, kind: '', canSignIn: false, since: 0, zones: [] }

/** The account of the developer. */
export const myCloudflare: MyCloudflare = {
  isConnected: true, since: NOW, error: '', leaving: [], tokenPage: cloudflare.tokenPage, userTokenPage: cloudflare.userTokenPage,
  zones: [{ name: 'dana.dev', account: 'Dana', status: 'active' }, { name: 'dana.org', account: 'Dana', status: 'active' }, { name: 'late.dev', account: 'Dana', status: 'pending' }],
  domains: [
    { name: 'dana.dev', project: 'api', port: 3000, state: 'connected', error: '' },
    { name: 'shop.dana.dev', project: 'other', port: 80, state: 'failed', error: 'shop.dana.dev is already used for something else at Cloudflare' },
  ],
}

export const addresses: Addresses = {
  base: 'example.com', here: '203.0.113.5', secondStep: true, zones: ['example.com', 'example.org'], isNew: false,
  doors: [
    { kind: 'owner', label: 'vps', name: 'vps.example.com', isOn: true, state: 'ready', error: null },
    { kind: 'dev', label: 'dev', name: 'dev.example.com', isOn: true, state: 'ready', error: null },
  ],
  allowed: [
    { id: 'a1', name: 'Home', range: '203.0.113.5', lastUsed: NOW, isHere: true, isCurrent: false },
    { id: 'a2', name: 'Office', range: '198.51.100.0/24', lastUsed: null, isHere: false, isCurrent: false },
  ],
}
export const browsers: BrowserList = {
  approved: [
    { id: 'b1', name: 'MacBook', kind: 'Safari on Mac', approved: NOW - 48 * HOUR, lastSeen: NOW, lastAddress: '203.0.113.5', isCurrent: false },
    { id: 'b2', name: 'Chrome on Windows', kind: 'Chrome on Windows', approved: NOW - 24 * HOUR, lastSeen: NOW - HOUR, lastAddress: '198.51.100.7', isCurrent: true },
  ],
  waiting: [{ id: 'w1', code: 'KTM-4XP', kind: 'Safari on iPhone', address: '203.0.113.5', at: NOW, until: NOW + 600_000 }],
}
/** Of a VPS that was just installed, once Cloudflare is connected. */
export const newAddresses: Addresses = {
  ...addresses, base: '', secondStep: false, allowed: [], isNew: true, doors: addresses.doors.map(door => ({ ...door, name: '', isOn: false, state: 'off' })),
}
export const secret = { secret: 'JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP', uri: 'otpauth://totp/VPS%20Control:admin?secret=JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP&issuer=VPS%20Control' }
export const recovery = Array.from({ length: 10 }, (_, i) => `K7WQ-${2222 + i}-X2MZ-Q5RT`)

const deployment = { commit: '0123456789abcdef', message: 'Change the title', createdAt: NOW, startedAt: NOW, finishedAt: NOW + 65_000, error: '', kept: true, size: 5 * 1024 ** 2 }
export const sites: Site[] = [
  {
    owner: 'owner', canManage: true, canPublish: true, diskGB: 1,
    name: 'docs', repository: 'someone/docs', branch: 'main', private: true, command: 'npm run build', output: 'dist', singlePage: false, env: ['VITE_API'], key: 'ssh-ed25519 AAAA docs', live: 2, error: '', address: 'docs.example.com', isPublic: true,
    deployments: [{ ...deployment, number: 3, state: 'failed', error: 'npm ended with 1', kept: false }, { ...deployment, number: 2, state: 'ready' }, { ...deployment, number: 1, state: 'ready', message: '' }],
  },
  { owner: 'owner', canManage: true, canPublish: true, diskGB: 1, name: 'plain', repository: 'someone/plain', branch: 'main', private: false, command: '', output: '.', singlePage: true, env: [], key: '', live: 0, error: 'GitHub did not answer', address: 'plain.example.com', isPublic: false, deployments: [] },
]

/** One that was typed and runs, one from a repository that failed, and one that just starts. */
export const functions: FunctionInstance[] = [
  {
    name: 'hello', owner: 'owner', state: 'ready', live: 2, url: 'https://hello.example.com', isPublic: true,
    config: { runtime: 'node', code: 'export default () => \'Hello\'\n', entry: 'index.mjs', memoryMB: 128, timeout: 30, concurrency: 10, schedules: [{ cron: '0 3 * * *', zone: 'Europe/Berlin', path: '/clean' }] },
    deployments: [{ number: 2, at: NOW, state: 'ready', error: '', ms: 4200, isKept: true }, { number: 1, at: NOW - HOUR, state: 'ready', error: '', ms: 3100, isKept: true }],
    lastRuns: [{ at: NOW, status: 200, ms: 12, error: '' }, { at: NOW - HOUR, status: 0, ms: 30_000, error: 'The function took too long, and was ended' }, { at: NOW - 2 * HOUR, status: 404, ms: 9, error: '' }],
  },
  {
    name: 'mailer', owner: 'dana', state: 'failed', live: 1, url: 'https://mailer.example.com', isPublic: false,
    config: { runtime: 'python', repository: 'someone/mailer', branch: 'main', folder: '.', private: true, entry: 'main.py', memoryMB: 256, timeout: 60, concurrency: 5, schedules: [] }, key: 'ssh-ed25519 AAAA mailer',
    deployments: [{ number: 2, at: NOW, state: 'failed', error: 'No module named requests', ms: 8000 }, { number: 1, at: NOW - HOUR, state: 'ready', error: '', ms: 9000, isKept: true }], lastRuns: [],
  },
  {
    name: 'resize', owner: 'owner', state: 'deploying', live: 0, url: '', isPublic: false,
    config: { runtime: 'python', code: 'def handler(request):\n    return "ok"\n', entry: 'main.py', memoryMB: 512, timeout: 30, concurrency: 2, schedules: [] },
    deployments: [{ number: 1, at: NOW, state: 'deploying', error: '', ms: 0 }], lastRuns: [],
  },
]
export const functionList: FunctionList = { functions, limits: null, used: { count: 3 } }
/** What the developer gets. */
export const developerFunctions: FunctionList = { functions: [functions[1]!], limits: { count: 10, cpu: 1, memoryGB: 1, diskGB: 5 }, used: { count: 1 } }

const appDeployment = { commit: 'fedcba9876543210', message: 'Show the price', createdAt: NOW, startedAt: NOW, finishedAt: NOW + 40_000, error: '', kept: true, state: 'ready' as const, waitedMs: 0 }
export const app: App = {
  repository: 'someone/shop', branch: 'main', private: true, folder: '.', kind: 'auto', buildCommand: '', startCommand: 'npm run serve', version: '', port: 3000, follow: true, extra: [], env: ['API_KEY'], added: ['DATABASE_URL', 'POSTGRES_URL'], key: 'ssh-ed25519 AAAA shop', extraKeys: [], live: 1, error: '',
  deployments: [
    { ...appDeployment, number: 4, version: 4, state: 'failed', error: 'The new version did not answer on its port within 90 seconds', kept: false, waitedMs: null },
    { ...appDeployment, number: 3, version: 1 }, { ...appDeployment, number: 2, version: 2, waitedMs: 2300 }, { ...appDeployment, number: 1, version: 1, message: '', waitedMs: 1 },
  ],
  databases: [{ kind: 'postgres', state: 'running', error: '', createdAt: NOW }],
}
export const noApp: App = { ...app, repository: '', branch: '', private: false, port: 0, follow: false, env: [], added: [], key: '', live: 0, deployments: [], databases: [] }

const bucket: Bucket = { name: 'photos', createdAt: NOW, bytes: 5 * GB, objects: 1200, limitGB: 10, origins: ['https://shop.example.com'] }
const storage: StorageState = {
  buckets: [bucket, { ...bucket, name: 'empty', bytes: 0, objects: 0, origins: [] }], roomGB: 30, paused: false, region: 'garage',
  keys: [{ id: 'GK123', name: 'shop-key', createdAt: NOW, rights: { photos: 'write', empty: 'read' } }],
}

const item = { exists: true, snapshots: 7, snapshotSize: GB, lastSnapshot: NOW, snapshotError: '', copies: 3, lastCopy: NOW, copySize: 2 * GB, copyError: '' }
const backups: BackupState = {
  settings: { time: '03:00', zone: 'Asia/Tokyo', snapshotDays: 7, copyDays: 30, uploadMbit: 0 }, nextRun: NOW + HOUR, spaceFree: 60 * GB, spaceTotal: 100 * GB,
  items: [
    { ...item, kind: 'project', name: 'shop', label: 'shop' },
    { ...item, kind: 'project', name: 'gone', label: 'gone', exists: false, snapshots: 0, lastSnapshot: 0 },
    { ...item, kind: 'folder', name: 'dashboard', label: 'Dashboard', copyError: 'The bucket does not answer' },
    { ...item, kind: 'folder', name: 'storage', label: 'Storage', snapshots: 0, snapshotSize: null, copies: 0 },
    { ...item, kind: 'folder', name: 'pool', label: 'Agent Pool', snapshots: 0, snapshotSize: null },
  ],
  place: { endpoint: 'https://s3.example.com', region: 'auto', bucket: 'copies', folder: 'vps', confirmed: true, size: 20 * GB, checkedAt: NOW, error: '', listed: true },
  working: { what: 'Copying shop', done: GB, total: 4 * GB },
}
const versions: BackupVersions = {
  snapshots: [{ name: 'auto-1', createdAt: NOW, automatic: true }, { name: 'mine', createdAt: NOW - HOUR, automatic: false }], copies: [{ id: 'abc', createdAt: NOW - 2 * HOUR, size: GB }],
}

const host: Host = {
  connected: true,
  status: { vmName: 'home-vps', cpu: 4, dynamicMemory: true, minGB: 2, maxGB: 8, memoryAssigned: 4 * GB, hostCPU: 16, hostMemory: 32 * GB, limitCPU: 12, limitMemoryGB: 24 },
}
export const pool: PoolState = { condition: 'running', proxy: true, accounts: 3, domain: 'agents.example.com' }

const people: Person[] = [
  { id: 'owner', name: 'admin', isOwner: true, isDisabled: false, isTemporary: false, rights: {}, devices: ['laptop'], limits: null, own: [], siteRights: {}, ownSites: [], secondStep: true },
  { id: 'p1', name: 'lan', isOwner: false, isDisabled: false, isTemporary: true, rights: { shop: 'manage', gone: 'view' }, devices: [], limits: nothing, own: [], siteRights: {}, ownSites: [], secondStep: false },
  { id: 'p2', name: 'minh', isOwner: false, isDisabled: true, isTemporary: false, rights: {}, devices: ['phone'], limits: nothing, own: [], siteRights: {}, ownSites: [], secondStep: false },
  { id: 'p4', name: 'dana', isOwner: false, isDisabled: false, isTemporary: false, rights: { blog: 'manage' }, devices: [], limits: { projects: 3, cpu: 4, memoryGB: 4, diskGB: 60 }, own: ['blog'], siteRights: {}, ownSites: [], functionLimits: { count: 10, cpu: 1, memoryGB: 1, diskGB: 5 }, ownFunctions: ['mailer'], secondStep: true },
]
const devices: Device[] = [
  { name: 'laptop', person: 'admin', ip: '10.213.77.2', agent: false, current: true, online: true, lastSeen: NOW, createdAt: NOW },
  { name: 'phone', person: 'minh', ip: '10.213.77.3', agent: false, current: false, online: false, lastSeen: null, createdAt: NOW },
  { name: 'windows-agent', person: '', ip: '10.213.77.4', agent: true, current: false, online: true, lastSeen: NOW, createdAt: NOW },
]
const containers: Container[] = [
  { id: 'c1', name: 'cache', image: 'redis:8', state: 'running', status: 'Up 2 hours', ports: '6379/tcp', cpu: '0.5%', mem: '10MiB / 8GiB' },
  { id: 'c2', name: 'job', image: 'job:1', state: 'exited', status: 'Exited (0)', ports: '', cpu: null, mem: null },
]
// More than one page of the table.
const services: Service[] = [
  { name: 'docker.service', active: 'active', sub: 'running', description: 'Docker' }, { name: 'broken.service', active: 'failed', sub: 'failed', description: 'Broken' },
  ...Array.from({ length: 80 }, (_, i) => ({ name: `unit-${i}.service`, active: 'inactive', sub: 'dead', description: `Unit ${i}` })),
]
const processes: Process[] = [{ pid: 42, user: 'vps', cpu: 3.21, mem: 1, rss: 50_000_000, command: 'vps-control serve' }]

export const settings: SettingsView = { cpuPercent: 90, memPercent: 85, diskPercent: 80, sustainMinutes: 5, telegramChatId: '123', sites: ['https://shop.example.com'], hasTelegramToken: true }
export const update: UpdateState = {
  current: '1.1.0', offer: { version: '1.2.0', notes: 'Something new\nSomething better' }, checkedAt: NOW, error: null, isRunning: false,
  run: { stage: 'done', version: '1.1.0', from: '1.0.0', at: NOW }, programs: { isConnected: true, version: '1.0.0', canUpdate: true, run: null },
}
const dyndns: DynDNS = { name: 'home.example.com', ip: '203.0.113.5', error: null }
// The second has a gap, as after a time that the VPS was off.
const history: HistoryPoint[] = [
  { ts: NOW - 120_000, cpu: 10, mem: 40, disk: 40, rx: 100, tx: 5000 }, { ts: NOW - 60_000, cpu: null, mem: null, disk: null, rx: null, tx: null }, { ts: NOW, cpu: 30, mem: 41, disk: 40, rx: 0, tx: 9000 },
]
const summary: InstanceSummary = {
  kind: 'project', name: 'shop', state: 'running', isPublished: true, startedAt: NOW - 50 * HOUR, limits: { cpu: 2, memory: 2 * GB, disk: 20 * GB },
  now: { cpu: 42, memory: 1.9 * GB, disk: 5 * GB, rx: 2048, tx: 512 }, health: { state: 'trouble', reasons: ['It uses 95% of its RAM'] }, forecast: [{ what: 'memory', at: NOW + 5 * HOUR }], requests: 1200, errors: 12,
}
const siteSummary: InstanceSummary = {
  ...summary, kind: 'site', name: 'docs', startedAt: 0, limits: { cpu: 0, memory: 0, disk: 0 }, now: { cpu: null, memory: null, disk: 3_000_000, rx: null, tx: null }, health: { state: 'good', reasons: [] }, forecast: [], requests: 40, errors: 0,
}
const functionSummary: InstanceSummary = { ...siteSummary, kind: 'function', name: 'hello', requests: 25, errors: 1, now: { ...siteSummary.now, disk: null } }
export const health: InstanceHealth[] = [summary, siteSummary, functionSummary, { ...summary, name: 'blog', health: { state: 'stopped' as const, reasons: ['It is turned off'] }, forecast: [], requests: 0, errors: 0 }]
  .map(({ kind, name, health, forecast, requests, errors }) => ({ kind, name, health, forecast, requests, errors }))
/** With a gap in the middle, and nothing known about the time before. */
export const statsOf = (range: StatsRange, more: Partial<StatsReport> = {}): StatsReport => ({
  range, start: NOW - 3 * HOUR, step: HOUR, since: NOW - 1.5 * HOUR,
  series: {
    cpu: [10, null, 42], memory: [GB, null, 1.9 * GB], disk: [5 * GB, null, 5 * GB], rx: [100, null, 2048], tx: [0, null, 512],
    requests: [400, null, 800], visitors: [30, null, 50], errors: [0, null, 12], bytes: [9000, null, 90_000], time: [20, null, 40], slow: [90, null, 1500],
  },
  totals: {
    cpu: { value: 26, before: null }, memory: { value: 1.4 * GB, before: null }, disk: { value: 5 * GB, before: null }, rx: { value: 1000, before: null }, tx: { value: 200, before: null }, kills: { value: 1, before: 0 },
    requests: { value: 1200, before: 1000 }, visitors: { value: 70, before: 0 }, errors: { value: 12, before: 24 }, bytes: { value: 99_000, before: 99_000 }, time: { value: 33, before: 10 }, slow: { value: 900, before: 90 },
  },
  status: [1, 0, 1100, 50, 37, 12], ports: [{ port: 3000, requests: 1100, errors: 12 }, { port: 8080, requests: 100, errors: 0 }], summary, ...more,
})
const siteStats = statsOf('24h', { ports: [], summary: siteSummary, series: { ...statsOf('24h').series, cpu: [null, null, null], memory: [null, null, null] } })
const functionStats: StatsReport = { ...siteStats, summary: functionSummary }
export const vpsStats: VpsStatsReport = {
  range: '24h', start: NOW - 3 * HOUR, step: HOUR, since: NOW - 90 * HOUR,
  series: {
    cpu: [10, 20, 30], memory: [3 * GB, null, 5 * GB], swap: [0, null, GB], room: [4 * GB, null, 6 * GB], disk: [40 * GB, null, 41 * GB], pool: [20 * GB, null, 21 * GB], rx: [1, null, 3], tx: [1, null, 3],
  },
  vps: {
    now: { cpu: 30, memory: 5 * GB, memoryTotal: 6 * GB, memoryCeiling: 16 * GB, swap: GB, swapTotal: 4 * GB, disk: 41 * GB, diskTotal: 100 * GB, pool: 21 * GB, poolTotal: 60 * GB, rx: 1, tx: 3 },
    forecast: [{ what: 'disk', at: NOW + 200 * HOUR, fastest: { kind: 'project', name: 'shop' } }],
  },
  instances: [
    { ...summary, name: 'blog', state: 'stopped', now: { cpu: null, memory: null, disk: 2 * GB, rx: null, tx: null }, health: { state: 'stopped', reasons: ['It is turned off'] }, forecast: [], requests: 0, errors: 0, owner: 'lan' },
    { ...siteSummary, owner: 'admin' }, { ...summary, owner: 'admin' },
  ],
}
const nothingYet: StatsReport = statsOf('24h', { since: 0, ports: [], status: [0, 0, 0, 0, 0, 0], summary: { ...summary, state: '', isPublished: false, health: { state: 'unknown', reasons: [] }, forecast: [] } })
export const inner: InnerContainer[] = [
  { name: 'shop-web-1', image: 'shop:4', state: 'running', status: 'Up 2 hours', cpu: 3.2, memory: 100_000_000 }, { name: 'shop-job-1', image: 'shop:4', state: 'exited', status: 'Exited (0)', cpu: 0, memory: 0 },
]
const STATS_RANGES = ['1h', '24h', '7d', '30d'] as const
const eachRange = (path: string, answer: object) => Object.fromEntries(STATS_RANGES.map(range => [`GET ${path}/stats?range=${range}`, { ...answer, range }]))
const log = { text: 'The first line\nThe last line' }

export const noGitHub: GitHubState = { isReady: false, name: '', installPage: '', account: null, app: null, error: null }
export const github: GitHubState = {
  isReady: true, name: 'Kerness abc123', installPage: 'https://github.com/apps/kerness-abc123/installations/new', error: null, account: { login: 'olivia', since: NOW, ended: false },
  app: { owner: 'olivia', page: 'https://github.com/settings/apps/kerness-abc123', since: NOW, people: 2, missing: [] },
}

export const agentKeys: AgentKey[] = [
  { id: 'k-1', name: 'claude-laptop', all: false, projects: ['shop'], mayCreate: true, mayReadGitHub: false, createdAt: NOW, until: NOW + 30 * 86_400_000, usedAt: NOW },
  { id: 'k-2', name: 'cursor', all: true, projects: [], mayCreate: false, mayReadGitHub: true, createdAt: NOW, until: NOW + 7 * 86_400_000, usedAt: 0 },
]

/** What a VPS in use answers. A page that asks for something new needs an example of it here. */
export const answers: Answers = {
  'GET /me': owner, 'GET /github': noGitHub, 'GET /projects': projects, 'GET /health': health, 'GET /domains': domains, 'GET /sites': sites, 'GET /functions': functionList, 'GET /storage': storage, 'GET /backups': backups, 'GET /host': host, 'GET /pool': pool,
  'GET /people': people, 'GET /devices': devices, 'GET /containers': containers, 'GET /services': services, 'GET /processes': processes, 'GET /events/people': ['admin', 'minh'], 'GET /events': events,
  'GET /settings': settings, 'GET /update': update, 'GET /endpoint': { endpoint: '203.0.113.5' }, 'GET /dyndns': dyndns, 'GET /cloudflare': cloudflare,
  'GET /my/cloudflare': myCloudflare, 'GET /own-domains': [],
  'GET /keys': agentKeys, 'GET /addresses': addresses, 'GET /browsers': browsers, 'GET /second-step': { isOn: true, left: 9 },
  'GET /history?range=1h': history, 'GET /history?range=24h': history, 'GET /history?range=7d': [],
  'GET /projects/shop/backups': versions, 'GET /backups/folders/dashboard': versions, 'GET /backups/folders/pool': { ...versions, snapshots: [] } satisfies BackupVersions,
  'GET /services/logs?name=broken.service': log, 'GET /services/logs?name=vps-control-pool.service': log, 'GET /containers/logs?name=cache': log, 'GET /sites/docs/log?deployment=3': log,
  ...eachRange('', vpsStats), ...eachRange('/projects/shop', statsOf('24h')), ...eachRange('/sites/docs', siteStats), 'GET /projects/shop/containers': inner,
  ...eachRange('/functions/hello', functionStats), 'GET /functions/hello/env': { env: ['API_KEY'] }, 'GET /functions/hello/output': log, 'GET /functions/hello/log?number=2': log, 'GET /functions/mailer/log?number=2': log, 'GET /functions/resize/log?number=1': log,
  'GET /projects/shop/app': app, 'GET /projects/shop/app/log?deployment=4': log, 'GET /projects/shop/app/output': log,
  'POST /backups/place/password': { password: 'seven-words' }, 'POST /pool/open': { url: 'http://localhost:8788/?pass=once' },
}

/** The same right after the installation, when there is nothing yet. */
export const emptyAnswers: Answers = {
  ...answers, ...eachRange('', { ...vpsStats, since: 0, instances: [] }), ...eachRange('/projects/shop', nothingYet), ...eachRange('/sites/docs', nothingYet),
  'GET /projects': { ...projects, projects: [] }, 'GET /health': [], 'GET /domains': { domains: [], connected: false, error: null } satisfies DomainState,
  'GET /cloudflare': noCloudflare, 'GET /dyndns': { name: '', ip: '', error: null } satisfies DynDNS,
  'GET /addresses': { ...newAddresses, zones: [], here: '', isNew: false } satisfies Addresses, 'GET /second-step': { isOn: false, left: 0 },
  'GET /sites': [], 'GET /functions': { functions: [], limits: null, used: { count: 0 } } satisfies FunctionList, 'GET /storage': { ...storage, buckets: [], keys: [] }, 'GET /backups': { ...backups, settings: { ...backups.settings, zone: '' }, items: [], place: null, working: null } satisfies BackupState,
  // The first visit tells the VPS the time zone of its owner.
  'PUT /backups': { ok: true },
  'GET /host': { connected: false, status: null } satisfies Host, 'GET /pool': { condition: 'off', proxy: false, accounts: 0, domain: '' } satisfies PoolState,
  'GET /keys': [], 'GET /people': [], 'GET /devices': [], 'GET /browsers': { approved: [], waiting: [] } satisfies BrowserList, 'GET /containers': [], 'GET /services': [], 'GET /processes': [], 'GET /events/people': ['admin', 'minh'], 'GET /events': [], 'GET /history?range=1h': [],
  'GET /settings': { ...settings, sites: [], telegramChatId: '', hasTelegramToken: false }, 'GET /update': { current: '', offer: null, checkedAt: null, error: null, run: null, isRunning: false, programs: null } satisfies UpdateState,
}
export const emptySnapshot: Snapshot = { ts: NOW, vmName: 'home-vps', guest: null, guestError: null, machine: null, sites: [], activeAlerts: [], lastEvent: null, newVersion: '', waitingBrowsers: 0 }
