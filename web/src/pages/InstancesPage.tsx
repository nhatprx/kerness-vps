import { useState } from 'react'
import { goTo, placeOf } from '../app/routes.ts'
import { api, bytes, num, usePoll } from '../lib.ts'
import type { Domain, DomainState, FunctionList, Me, OwnDomain, ProjectList, Site } from '../types.ts'
import { Button } from '../ui/Button.tsx'
import { Loading, Notice } from '../ui/Notice.tsx'
import { Select } from '../ui/Select.tsx'
import { Table } from '../ui/Table.tsx'
import { useAction } from '../ui/useAction.ts'
import { Names } from './DomainParts.tsx'
import { useFunctionActions } from './FunctionParts.tsx'
import { HealthCell, healthOrder, instancesOf, OwnAllowance, Promised, Share, Size, StateChip, useHealth, VisitorsCell, type Instance } from './InstanceParts.tsx'
import { allowanceOf, useProjectActions } from './ProjectActions.tsx'
import { useSiteActions } from './SiteParts.tsx'

const ALL = ''
const TYPES = ['Machine', 'App', 'Static site', 'Function'] as const
const STATES = [{ value: 'running', name: 'Running' }, { value: 'stopped', name: 'Stopped' }, { value: 'attention', name: 'Needs attention' }]
const NO_FILTER = { search: '', type: ALL, state: ALL, owner: ALL }

/** Every word has to be somewhere in what the row says. */
function fits(one: Instance, { search, type, state, owner }: typeof NO_FILTER) {
  const text = [one.name, one.type, one.about, one.owner, ...(one.names ?? []).map(({ name }) => name)].join(' ').toLowerCase()
  return search.toLowerCase().split(/\s+/).every(word => text.includes(word))
    && (type === ALL || one.type === type) && (owner === ALL || one.owner === owner)
    && (state === ALL || (state === 'attention' ? one.needsAttention : one.is === state))
}

const NO_PROJECTS: ProjectList = { projects: [], capacity: { cpu: 0, memoryGB: 0, memoryNowGB: 0, diskGB: 0, diskFreeGB: 0 }, images: [] }

/** Machines, apps, static sites and functions in one list. The server only sends what `me` may see, and refuses all that is not offered here. */
export function InstancesPage({ me, hasPool = false }: { me: Me; hasPool?: boolean }) {
  const { isOwner, limits } = me
  const { data: known, error, reload } = usePoll<ProjectList>('/projects', 5000)
  const { data: sites, error: sitesError, reload: reloadSites } = usePoll<Site[]>('/sites', 5000)
  const { data: functions, error: functionsError, reload: reloadFunctions } = usePoll<FunctionList>('/functions', 5000)
  const { data: web, error: webError, reload: reloadWeb } = usePoll<DomainState>('/domains', 5000)
  const { data: own } = usePoll<OwnDomain[]>('/own-domains', 5000)
  const health = useHealth()
  // Static sites need no Incus, so they stay here when it does not answer.
  const list = known ?? (error === null ? null : NO_PROJECTS)
  const { run } = useAction()
  const [filter, setFilter] = useState(NO_FILTER)
  const ofProjects = useProjectActions({ me, hasPool, list, sites, web, reload, reloadWeb })
  const ofSites = useSiteActions({ me, sites, web, reload: reloadSites, reloadWeb })
  const ofFunctions = useFunctionActions({ reload: reloadFunctions })
  if (!list || !sites) return <Loading error={error ?? sitesError} />

  const all = instancesOf({ list, sites, functions: functions?.functions ?? [], web, own, health })
  const shown = all.filter(one => fits(one, filter))
  const allowance = allowanceOf(me, list.projects, sites)
  /** For somebody who may have instances of their own. */
  const allowed = functions?.limits
  const isMaker = isOwner || (limits?.projects ?? 0) > 0
  const isFunctionMaker = (allowed?.count ?? 0) > 0
  const hasFunctionRoom = isFunctionMaker && functions!.used.count < allowed!.count
  const hasRoom = !allowance || (allowance.left.projects > 0 && allowance.left.diskGB > 0)
  const lost = !isOwner || !known ? [] : web?.domains.filter(({ project, site, function: fn }) => (project && !list.projects.some(({ name }) => name === project)) || (site && !sites.some(({ name }) => name === site)) || (fn && functions && !functions.functions.some(({ name }) => name === fn))) ?? []
  const owners = [...new Set(all.map(({ owner }) => owner).filter(Boolean))]
  const isShared = isOwner && owners.some(owner => owner !== 'owner')
  const nameOf = (owner: string) => (owner === 'owner' ? 'You' : owner || '–')
  const removeName = ({ name, project, site, function: fn }: Domain) => { void run(() => api(`/${project ? `projects/${project}` : site ? `sites/${site}` : `functions/${fn}`}/domains/${name}`, 'DELETE')).then(reloadWeb) }
  const add = (isMaker || isFunctionMaker) && known && <Button look="primary" disabled={!(isMaker && hasRoom) && !hasFunctionRoom} onClick={() => goTo('#instances/new')}>New instance</Button>
  const set = (part: Partial<typeof filter>) => setFilter(old => ({ ...old, ...part }))
  return (
    <>
      <div className="flex shrink-0 items-center justify-between gap-3">
        <p className="max-w-180 text-mini text-text-secondary">An app or an empty machine is a small Linux machine of its own, with its own CPU, RAM, disk and network, and cannot reach the others. A static site only has files, and a function only runs while somebody calls it, so they need none of that.</p>
        {all.length > 0 && add}
      </div>
      {(error ?? sitesError) && <Notice tone="danger">{error ?? sitesError}</Notice>}
      {functionsError && <Notice tone="warning">Functions: {functionsError}</Notice>}
      {(web?.error ?? webError) && <Notice tone="warning">Domains: {web?.error ?? webError}</Notice>}
      {lost.map(domain => (
        <Notice key={domain.name} tone="warning">
          {domain.name} leads to the instance {domain.project ?? domain.site ?? domain.function}, which does not exist any more.{' '}
          <button type="button" className="underline underline-offset-2" onClick={() => removeName(domain)}>Remove this domain</button>
        </Notice>
      ))}
      {isOwner && list.projects.length > 0 && <Promised data={list} />}
      {known && allowance && isMaker && <OwnAllowance {...allowance} />}
      {allowed && isFunctionMaker && <p className="shrink-0 text-mini text-text-secondary">{functions!.used.count} of your {allowed.count} functions are in use. All together they may use {allowed.cpu} CPU, {allowed.memoryGB} GB of RAM and {allowed.diskGB} GB of disk.</p>}
      {known && isMaker && !hasRoom && <Notice tone="info">You have used what you were given, so there is no room for another instance{hasFunctionRoom && ' except a function'}. Make one smaller, delete one, or ask the owner of the VPS for more.</Notice>}
      {all.length > 1 && <div role="search" aria-label="Instances" className="grid shrink-0 grid-cols-2 gap-2 sm:flex">
        <input type="search" aria-label="Search" placeholder="Search by name, repository or address" className="field h-8 min-w-0 px-3 text-mini max-sm:col-span-2 sm:w-72" value={filter.search} onChange={e => set({ search: e.target.value })} />
        <Select aria-label="Kind" value={filter.type} onChange={type => set({ type })} options={[{ value: ALL, name: 'All kinds' }, ...TYPES.map(value => ({ value, name: value }))]} />
        <Select aria-label="State" value={filter.state} onChange={state => set({ state })} options={[{ value: ALL, name: 'All states' }, ...STATES]} />
        {isShared && <Select aria-label="Person" value={filter.owner} onChange={owner => set({ owner })} options={[{ value: ALL, name: 'All people' }, ...owners.map(value => ({ value, name: nameOf(value) }))]} />}
      </div>}
      <Table label="Instances" items={shown} isPaged={shown.length > 25} idOf={({ kind, name }) => `${kind} ${name}`} nameOf={({ name, kind }) => (kind === 'site' && list.projects.some(one => one.name === name) ? `the site ${name}` : name)}
        actionsOf={({ project, site, fn }) => (project ? ofProjects.actionsOf(project) : site ? ofSites.actionsOf(site) : ofFunctions.actionsOf(fn!))}
        empty={all.length > 0 ? <div className="flex flex-col items-center gap-3"><p>No instance fits.</p><Button onClick={() => setFilter(NO_FILTER)}>Show all</Button></div>
          : !known ? 'The other instances cannot be shown now.' : !isMaker && !isFunctionMaker ? 'No instance is shared with you yet. Ask the owner of the VPS.' : <div className="flex flex-col items-center gap-3">
            <p className="text-small text-text">No instances yet</p>
            <p className="max-w-110">Deploy an app, a website or a function, or start with an empty Linux machine. Each one is kept apart, so if one breaks, the others keep running.</p>
            {add}
          </div>}
        columns={[
          { name: 'Instance', sortBy: ({ name }) => name, show: one => {
            const about = [one.type, isShared && one.owner && one.owner !== 'owner' && `of ${one.owner}`, one.about].filter(Boolean).join(' · ')
            return <div className="min-w-0 py-1.5 @max-3xl:py-0">
              <a href={placeOf(one)} className="block truncate text-text underline-offset-2 hover:underline">{one.name}</a>
              <p title={about} className="truncate text-micro text-text-muted">{about}</p>
            </div>
          } },
          { name: 'State', width: 'w-38', sortBy: ({ state }) => state.text, show: ({ state }) => <StateChip state={state} /> },
          { name: 'Health', width: 'w-30', sortBy: healthOrder, show: one => <HealthCell one={one} /> },
          // Without the domains nobody knows whether it is private.
          { name: 'Address', width: 'w-44', from: '4xl', show: ({ names }) => (names ? <Names names={names} /> : '–') },
          { name: 'CPU', width: 'w-14', isNumber: true, sortBy: ({ cpu }) => cpu, show: ({ cpu, project }) => (cpu === null ? '–' : <span title={`Of the ${num(project!.limits.cpu)} CPU that it may use`}>{num(cpu, cpu < 10 ? 1 : 0)}%</span>) },
          { name: 'RAM', width: 'w-28', sortBy: ({ memory }) => memory, show: ({ project, fn, memory }) => (project ? <Size label="RAM" used={memory} limitGB={project.limits.memoryGB} /> : fn ? <span title="Only while it runs">At most {fn.config.memoryMB} MB</span> : <span title="All static sites share one web server">Shared</span>) },
          { name: 'Disk', width: 'w-26', from: '6xl', isOnlyColumn: true, sortBy: ({ disk }) => disk, show: ({ project, fn, disk }) => (fn ? <span title="All functions of a person share their disk">Shared</span> : project ? <Size label="Disk" used={disk} limitGB={project.limits.diskGB} /> : <Share label="Disk" percent={undefined} text={bytes(disk ?? 0, 0)} />) },
          { name: 'Visitors, 24 h', width: 'w-27', isNumber: true, sortBy: ({ stats }) => stats?.visitors ?? null, show: ({ stats }) => <VisitorsCell stats={stats} /> },
        ]} />
      {ofProjects.modals}
      {ofSites.modals}
      {ofFunctions.modals}
    </>
  )
}
