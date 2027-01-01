import type { ReactNode } from 'react'
import { placeOf, type InstanceId } from '../app/routes.ts'
import { bytes, num, usePoll } from '../lib.ts'
import { HEALTH, untilFull, type Health, type InstanceHealth } from '../stats.ts'
import type { Allowance, DomainState, FunctionInstance, OwnDomain, Project, ProjectList, Site } from '../types.ts'
import { Figures, Meter, toneOf } from '../ui/Figures.tsx'
import { Notice } from '../ui/Notice.tsx'
import { DotStatus, Status, type Tone } from '../ui/Status.tsx'
import { overOf } from './Ceilings.tsx'
import type { Names } from './DomainParts.tsx'
import { aboutFunction, functionStateOf, namesOfFunction } from './FunctionParts.tsx'
import { canGrow, sumOf } from './ProjectForms.tsx'
import { siteStateOf } from './SiteParts.tsx'

type State = { tone: Tone; text: string }

/** One row in the list of instances. A machine and an app are a project, a static site is a site, and a function is one. */
export interface Instance extends InstanceId {
  type: 'Machine' | 'App' | 'Static site' | 'Function'
  owner: string
  /** What it was made from. */
  about: string
  state: State
  /** What it is, for the filter. */
  is: 'running' | 'stopped' | 'busy'
  needsAttention: boolean
  health: Health | undefined
  /** What the VPS has measured about it. Missing for something new. */
  stats: InstanceHealth | undefined
  /** In percent of its limit, or null while it is not known. */
  cpu: number | null
  /** In bytes, or null while it is not known. */
  memory: number | null
  disk: number | null
  /** null when it is not known whether it has any. */
  names: Parameters<typeof Names>[0]['names'] | null
  project?: Project
  site?: Site
  fn?: FunctionInstance
}

const MACHINES = { running: { tone: 'success', text: 'Running' }, stopped: { tone: 'neutral', text: 'Stopped' }, other: { tone: 'warning', text: 'Unknown' } } as const

/** The machine counts first, and then what happens with its app. */
export function projectStateOf({ busy, state, app }: Pick<Project, 'busy' | 'state' | 'app'>): State {
  if (busy) return { tone: 'info', text: `${busy}…` }
  if (state !== 'running' || !app) return MACHINES[state]
  if (app.isDraft) return { tone: 'warning', text: 'Setup not finished' }
  if (app.state === 'waiting' || app.state === 'building') return { tone: 'info', text: app.isLive ? 'Building a new version…' : 'Building…' }
  if (app.state === 'starting') return { tone: 'info', text: 'Starting…' }
  if (app.state === 'failed') return app.isLive ? { tone: 'warning', text: 'Last deployment failed' } : { tone: 'danger', text: 'Deployment failed' }
  return app.isLive ? MACHINES.running : { tone: app.error ? 'warning' : 'info', text: app.error ? 'No access to the code' : 'Not deployed yet' }
}

/** What leads to a project: domains of the owner, those of its developer, and what Publish made. */
export const namesOfProject = ({ name, isPublic, publicPorts }: Project, web: DomainState | null, own: OwnDomain[] | null) => web && [
  ...web.domains.filter(({ project }) => project === name), ...(own ?? []).filter(({ project }) => project === name),
  ...(isPublic ? publicPorts.map(({ address, progress }) => ({ name: address, progress })) : []),
]
export const namesOfSite = ({ name, address, isPublic, progress }: Site, web: DomainState | null) => web && [
  ...web.domains.filter(({ site }) => site === name), ...(isPublic ? [{ name: address, progress }] : []),
]

/** While something is done with it, or its app never ran, what the VPS measures says nothing: of course nothing answers. */
export const healthOfProject = ({ busy, state, app }: Project, health: Health | undefined) => (busy || state !== 'running' || (app && !app.isLive) ? undefined : health)

const isBad = ({ tone }: State, health: Health | undefined) => tone === 'warning' || tone === 'danger' || health?.state === 'trouble' || health?.state === 'no answer'

interface Lists { list: ProjectList; sites: Site[]; functions: FunctionInstance[]; web: DomainState | null; own: OwnDomain[] | null; health: InstanceHealth[] | null }

/** All lists of the server as one, by name. */
export function instancesOf({ list: { projects, images }, sites, functions, web, own, health }: Lists): Instance[] {
  const statsOf = (kind: Instance['kind'], name: string) => health?.find(one => one.kind === kind && one.name === name)
  return [
    ...projects.map((project): Instance => {
      const { name, app, image, owner, usage, pool, busy, state: machine } = project
      const state = projectStateOf(project), stats = statsOf('project', name), itsHealth = healthOfProject(project, stats?.health)
      return {
        kind: 'project', name, project, owner, state, stats, health: itsHealth, cpu: usage?.cpu ?? null, type: app ? 'App' : 'Machine', is: busy ? 'busy' : machine === 'running' ? 'running' : 'stopped',
        about: `${images.find(({ id }) => id === image)?.label ?? image}${pool ? ', uses Agent Pool' : ''}`,
        needsAttention: isBad(state, itsHealth), memory: usage?.memory ?? null, disk: usage?.disk ?? null, names: namesOfProject(project, web, own),
      }
    }),
    ...sites.map((site): Instance => {
      const { name, owner, repository, branch, live } = site
      const state = siteStateOf(site), stats = statsOf('site', name), itsHealth = stats?.health
      return {
        kind: 'site', name, site, owner, state, stats, health: itsHealth, cpu: null, type: 'Static site', is: state.tone === 'info' ? 'busy' : live ? 'running' : 'stopped',
        about: repository && `${repository}, ${branch}`, needsAttention: isBad(state, itsHealth), memory: null, disk: diskOf(site), names: namesOfSite(site, web),
      }
    }),
    ...functions.map((fn): Instance => {
      const { name, owner = '', config, live } = fn
      const state = functionStateOf(fn), stats = statsOf('function', name), itsHealth = live ? stats?.health : undefined
      return {
        kind: 'function', name, fn, owner, state, stats, health: itsHealth, cpu: null, type: 'Function', is: fn.state === 'deploying' ? 'busy' : live ? 'running' : 'stopped',
        about: aboutFunction(config), needsAttention: isBad(state, itsHealth), memory: null, disk: null, names: namesOfFunction(fn, web),
      }
    }),
  ].sort((a, b) => a.name.localeCompare(b.name) || a.kind.localeCompare(b.kind))
}

/** What its versions take on the disk of the VPS. */
export const diskOf = ({ deployments }: Site) => deployments.reduce((sum, { size, kept }) => sum + (kept ? size : 0), 0)

/** Only when it says more than the state: something that is off needs no word about its health. */
export const HealthLine = ({ health }: { health: Health | undefined }) => health && health.state !== 'unknown' && health.state !== 'stopped' && (
  <span title={health.reasons.join('. ') || 'It runs, answers, and has room left.'} className="block"><DotStatus tone={HEALTH[health.state].tone}>{HEALTH[health.state].text}</DotStatus></span>
)
/** The worst first. What has no health of its own comes last. */
const BY_HEALTH = ['no answer', 'trouble', 'good']
export const healthOrder = ({ health }: Instance) => { const at = BY_HEALTH.indexOf(health?.state ?? ''); return at < 0 ? null : at }

/** In the list: its health, what runs out first, and the way to its statistics. */
export function HealthCell({ one }: { one: Instance }) {
  const { health, stats, name } = one
  if (healthOrder(one) === null) return '–'
  const first = stats?.forecast.toSorted((a, b) => a.at - b.at)[0]
  const isOut = first && `${first.what === 'memory' ? 'RAM' : 'Disk'} full ${untilFull(first.at)}`
  return (
    <a href={placeOf(one, 'stats')} aria-label={`${HEALTH[health!.state].text}${isOut ? `, ${isOut}` : ''}. Statistics of ${name}`} className="block min-w-0 underline-offset-2 hover:underline">
      <HealthLine health={health} />{isOut && <span title={isOut} className="block truncate text-micro text-warning">{isOut}</span>}
    </a>
  )
}

/** Visitors of the last 24 hours, with their requests. */
export function VisitorsCell({ stats }: { stats: InstanceHealth | undefined }) {
  if (!stats) return '–'
  const { visitors, requests, errors } = stats
  const more = `${num(requests)} request${requests === 1 ? '' : 's'}${errors > 0 ? `, ${num(errors)} failed` : ''}`
  return <div className="min-w-0"><p>{num(visitors)}</p>{requests > 0 && <p title={more} className={`truncate text-micro ${errors > 0 ? 'text-warning' : 'text-text-muted'}`}>{errors > 0 ? `${num(errors)} failed` : more}</p>}</div>
}
export const StateChip = ({ state: { tone, text } }: { state: State }) => <Status tone={tone}>{text}</Status>

export const useHealth = () => usePoll<InstanceHealth[]>('/health', 15_000).data

/** What something uses of its own limit. Only the limit while it is not running. */
export function Share({ label, percent, text }: { label: string; percent: number | undefined; text: ReactNode }) {
  return (
    <div className="flex flex-col gap-1 tabular-nums @max-3xl:w-34">
      <span>{text}</span>
      {percent !== undefined && <Meter label={label} percent={percent} tone={toneOf(percent)} />}
    </div>
  )
}

export function Size({ label, used, limitGB }: { label: string; used: number | null | undefined; limitGB: number }) {
  const limit = limitGB * 1024 ** 3
  return used == null ? <Share label={label} percent={undefined} text={`At most ${limitGB} GB`} />
    : <Share label={label} percent={(used / limit) * 100} text={`${used < 1024 ** 3 ? bytes(used, 0) : num(used / 1024 ** 3, 1)} / ${limitGB} GB`} />
}

/** What the own instances of a developer may use, of what they may. */
export function OwnAllowance({ allowed, used }: { allowed: Allowance; used: Allowance }) {
  const figure = (name: string, key: keyof Allowance, unit = '') => ({
    name, value: `${num(used[key])} / ${num(allowed[key])}${unit}`, percent: allowed[key] > 0 ? (used[key] / allowed[key]) * 100 : 0, detail: `${num(Math.max(0, allowed[key] - used[key]))}${unit} left`,
  })
  return <Figures label="What you may use" figures={[figure('Your instances', 'projects'), figure('CPU', 'cpu', ' CPU'), figure('RAM', 'memoryGB', ' GB'), figure('Disk', 'diskGB', ' GB')]} />
}

/** What all machines together use of the VPS, and the most that they may use. */
export function Promised({ data: { projects, capacity } }: { data: ProjectList }) {
  const most = sumOf(projects)
  const over = overOf(most, capacity)
  const cpu = projects.reduce((sum, { limits, usage }) => sum + (usage ? usage.cpu * limits.cpu / 100 : 0), 0)
  const memory = projects.reduce((sum, { usage }) => sum + (usage?.memory ?? 0), 0) / 1024 ** 3
  const isFull = capacity.diskFreeGB < capacity.diskGB / 10
  const figure = (name: string, used: number, all: number, unit: string, detail: string) =>
    ({ name, detail, percent: all > 0 ? (used / all) * 100 : 0, value: `${num(used, 1)} / ${num(all)} ${unit}` })
  return (
    <>
      <Figures label="What the instances use of the VPS" figures={[
        figure('CPU in use', cpu, capacity.cpu, 'CPU', `At most ${num(most.cpu)} CPU, all limits together`),
        figure('RAM in use', memory, capacity.memoryGB, 'GB',
          `At most ${num(most.memoryGB)} GB, all limits together${canGrow(capacity) ? `. The VPS has ${num(capacity.memoryNowGB, 1)} GB now, and gets more when it needs it` : ''}`),
        { ...figure('Disk in use', capacity.diskGB - capacity.diskFreeGB, capacity.diskGB, 'GB', `At most ${num(most.diskGB)} GB, all limits together. ${num(capacity.diskFreeGB)} GB are free`),
          ...(isFull && { note: { tone: 'danger' as const, text: 'Nearly full' } }) },
      ]} />
      {isFull && <Notice tone="danger">Only {num(capacity.diskFreeGB)} GB of the disk for instances are free. When it is full, no instance can write any more data.</Notice>}
      {over && <Notice tone="info">Together, the instances may use up to {over}, which is more than the VPS has. That is fine: a limit is the most that an instance can use, and what it leaves unused is free for the others. If all need it at the same time, they slow down, run short of RAM, or cannot write any more data.</Notice>}
    </>
  )
}
