import { useState } from 'react'
import { api, bytes, num, usePoll } from '../lib.ts'
import type { DomainState, Me, Project, ProjectLimits, ProjectList, Verb } from '../types.ts'
import type { Action } from '../ui/ActionMenu.tsx'
import { Button } from '../ui/Button.tsx'
import { ConfirmModal, type Confirmation } from '../ui/ConfirmModal.tsx'
import { Figures, Meter, toneOf } from '../ui/Figures.tsx'
import { Loading, Notice } from '../ui/Notice.tsx'
import { Status } from '../ui/Status.tsx'
import { Table, TwoLines } from '../ui/Table.tsx'
import { useAction } from '../ui/useAction.ts'
import { DomainLink } from './DomainParts.tsx'
import { ProjectKeyModal } from './PoolShare.tsx'
import { DomainsModal } from './ProjectDomains.tsx'
import { LimitsModal, NewProjectModal } from './ProjectForms.tsx'

const STATES = {
  running: { tone: 'success', text: 'Running' },
  stopped: { tone: 'neutral', text: 'Stopped' },
  other: { tone: 'warning', text: 'Unknown' },
} as const

/** The server only sends the projects that `me` may see, and refuses all that is not offered here. */
export function ProjectsPage({ me: { isOwner, rights }, hasPool = false }: { me: Me; hasPool?: boolean }) {
  const { data, error, reload } = usePoll<ProjectList>('/projects', 5000)
  const { data: web, error: webError, reload: reloadWeb } = usePoll<DomainState>('/domains', 5000)
  const { run } = useAction()
  const [isCreating, setIsCreating] = useState(false)
  const [changing, setChanging] = useState<Project | null>(null)
  const [publishing, setPublishing] = useState<string | null>(null)
  const [confirmation, setConfirmation] = useState<Confirmation | null>(null)
  /** Of a project that just got Agent Pool. The server shows it only once. */
  const [poolKey, setPoolKey] = useState<{ project: string; value: string } | null>(null)
  if (!data) return <Loading error={error} />

  /** Does not wait: the work can take minutes, and the list shows it as `busy`. */
  const start = (path: string, method: string, body: unknown) => {
    void run(() => api(path, method, body)).then(reload)
    // The server has marked the project as busy by then.
    setTimeout(reload, 500)
  }
  const setState = (name: string, verb: Verb) => start(`/projects/${name}/state`, 'POST', { verb })
  const ask = (rest: Omit<Confirmation, 'action'>, action: () => void) => setConfirmation({ ...rest, action: async () => action() })

  const askPool = ({ name, pool }: Project) => setConfirmation(pool ? {
    title: `Stop using Agent Pool in ${name}?`, button: 'Stop using it',
    text: 'Programs in the project can no longer use your accounts, and its key ends.',
    action: async () => { await api(`/projects/${name}/pool`, 'PUT', { on: false }); await reload() },
  } : {
    title: `Use Agent Pool in ${name}?`, button: 'Use it',
    text: 'Programs in the project can then use your Claude and Codex accounts, with a key made for it. Everybody who can open the project can read that key, so this only works for a project that you share with nobody.',
    action: async () => {
      const { key } = await api<{ key: string }>(`/projects/${name}/pool`, 'PUT', { on: true })
      setPoolKey({ project: name, value: key })
      await reload()
    },
  })

  const actionsOf = (project: Project): Action[] => {
    const { name, state, busy } = project
    if (busy || !(isOwner || rights[name] === 'manage')) return []
    const limits = { name: 'Change resources', onSelect: () => setChanging(project) }
    const domains = { name: 'Domains', onSelect: () => setPublishing(name) }
    const changePool = { name: project.pool ? 'Stop using Agent Pool' : 'Use Agent Pool', onSelect: () => askPool(project) }
    const settings = isOwner ? [limits, domains, ...(project.pool || (hasPool && project.pool !== undefined) ? [changePool] : [])] : []
    const remove = { name: 'Delete', onSelect: () => ask({
      title: `Delete project ${name}?`, button: 'Delete', isDanger: true, typeName: name,
      text: 'This Linux machine and all data in it are deleted for good. This cannot be undone.',
    }, () => start(`/projects/${name}`, 'DELETE', { confirm: name })) }
    if (state === 'stopped') return [...settings, { name: 'Start', onSelect: () => setState(name, 'start') }, ...(isOwner ? [remove] : [])]
    return [
      ...(state === 'running' ? [{ name: 'Terminal', onSelect: () => { location.hash = `terminal/${name}` } }] : []),
      ...settings,
      { name: 'Restart', onSelect: () => ask({ title: `Restart ${name}?`, text: 'All apps in this project are interrupted for a moment.', button: 'Restart' }, () => setState(name, 'restart')) },
      { name: 'Stop', onSelect: () => ask({ title: `Stop ${name}?`, text: 'All apps in this project stop until you start it again. The data is kept.', button: 'Stop' }, () => setState(name, 'stop')) },
      ...(isOwner ? [remove] : []),
    ]
  }
  const lost = web?.domains.filter(({ project }) => project && !data.projects.some(({ name }) => name === project)) ?? []
  const create = <Button look="primary" onClick={() => setIsCreating(true)}>Create project</Button>
  return (
    <>
      <div className="flex shrink-0 items-center justify-between gap-3">
        <p className="max-w-180 text-mini text-text-secondary">Each project is a small Linux machine of its own, with its own CPU, RAM, disk and network. It cannot reach other projects.</p>
        {isOwner && data.projects.length > 0 && create}
      </div>
      {error && <Notice tone="danger">{error}</Notice>}
      {(web?.error ?? webError) && <Notice tone="warning">Domains: {web?.error ?? webError}</Notice>}
      {lost.map(({ name, project }) => (
        <Notice key={name} tone="warning">
          {name} leads to the project {project}, which does not exist any more.{' '}
          <button type="button" className="underline underline-offset-2" onClick={() => run(() => api(`/projects/${project}/domains/${name}`, 'DELETE')).then(reloadWeb)}>Remove this domain</button>
        </Notice>
      ))}
      {isOwner && <Promised data={data} />}
      <Table label="Project" items={data.projects} idOf={({ name }) => name} nameOf={({ name }) => name} actionsOf={actionsOf}
        empty={!isOwner ? 'No project is shared with you yet. Ask the owner of the VPS.' : <div className="flex flex-col items-center gap-3">
          <p className="text-small text-text">No projects yet</p>
          <p className="max-w-110">Create one project per app to keep them apart. If one project breaks, the others keep running.</p>
          {create}
        </div>}
        columns={[
          { name: 'Project', show: ({ name, image, pool }) => <TwoLines main={name} sub={`${data.images.find(({ id }) => id === image)?.label ?? image}${pool ? ', uses Agent Pool' : ''}`} /> },
          { name: 'State', width: 'w-36', show: ({ state, busy }) => <Status tone={busy ? 'info' : STATES[state].tone}>{busy ? `${busy}…` : STATES[state].text}</Status> },
          { name: 'Domains', width: 'w-40', show: ({ name }) => {
            const mine = web?.domains.filter(({ project }) => project === name) ?? []
            return mine.length > 0 ? <div className="flex min-w-0 flex-col">{mine.map(domain => <DomainLink key={domain.name} domain={domain} />)}</div> : '–'
          } },
          { name: 'CPU', width: 'w-30', show: ({ limits, usage }) => <Share label="CPU" percent={usage?.cpu} text={usage ? `${num(usage.cpu)}% of ${limits.cpu} CPU` : `${limits.cpu} CPU`} /> },
          { name: 'RAM', width: 'w-30', show: ({ limits, usage }) => <Size label="RAM" used={usage?.memory} limitGB={limits.memoryGB} /> },
          { name: 'Disk', width: 'w-30', show: ({ limits, usage }) => <Size label="Disk" used={usage?.disk} limitGB={limits.diskGB} /> },
          { name: 'IP address', width: 'w-28', show: ({ ip }) => ip ?? '–' },
        ]} />
      {isCreating && <NewProjectModal list={data} onClose={() => setIsCreating(false)} onCreate={project => { setIsCreating(false); start('/projects', 'POST', project) }} />}
      {changing && <LimitsModal project={changing} capacity={data.capacity} onClose={() => setChanging(null)} onSaved={reload} />}
      {publishing && web && <DomainsModal target={{ project: publishing }} state={web} onChanged={reloadWeb} onClose={() => setPublishing(null)} />}
      {/* The question before is still open when the key comes. */}
      {poolKey && !confirmation && <ProjectKeyModal {...poolKey} onClose={() => setPoolKey(null)} />}
      {confirmation && <ConfirmModal confirmation={confirmation} onClose={() => setConfirmation(null)} />}
    </>
  )
}

/** What a project uses of its own limit. Only the limit while it is not running. */
function Share({ label, percent, text }: { label: string; percent: number | undefined; text: string }) {
  return (
    <div className="flex flex-col gap-1 tabular-nums @max-3xl:w-34">
      <span>{text}</span>
      {percent !== undefined && <Meter label={label} percent={percent} tone={toneOf(percent)} />}
    </div>
  )
}

function Size({ label, used, limitGB }: { label: string; used: number | null | undefined; limitGB: number }) {
  const limit = limitGB * 1024 ** 3
  return used == null ? <Share label={label} percent={undefined} text={`${limitGB} GB`} />
    : <Share label={label} percent={(used / limit) * 100} text={`${used < 1024 ** 3 ? bytes(used, 0) : num(used / 1024 ** 3, 1)} / ${limitGB} GB`} />
}

/** How much has been promised to all projects together. */
function Promised({ data: { projects, capacity } }: { data: ProjectList }) {
  const sum = (key: keyof ProjectLimits) => projects.reduce((total, { limits }) => total + limits[key], 0)
  const isOver = (key: keyof ProjectLimits) => sum(key) > capacity[key]
  const figure = (name: string, key: keyof ProjectLimits, unit: string, detail: string) => {
    return {
      name, detail, percent: (sum(key) / capacity[key]) * 100, value: `${num(sum(key))} / ${num(capacity[key])} ${unit}`,
      ...(isOver(key) && { note: { tone: key === 'diskGB' ? 'warning' as const : 'info' as const, text: 'More than there is' } }),
    }
  }
  const notes = [
    (isOver('cpu') || isOver('memoryGB')) && 'It is fine to give out more CPU and RAM than there is, because projects share them. They only slow down or run short of RAM when all are busy at once.',
    isOver('diskGB') && 'More disk is given out than there is. When the real space runs out, no project can write any more data.',
  ].filter(Boolean)
  return (
    <>
      <Figures label="Resources given to projects" figures={[
        figure('CPU given out', 'cpu', 'CPU', `To ${projects.length} project${projects.length === 1 ? '' : 's'}`),
        figure('RAM given out', 'memoryGB', 'GB', 'A project only takes what it really uses'),
        figure('Disk given out', 'diskGB', 'GB', `${num(capacity.diskFreeGB)} GB really free`),
      ]} />
      {notes.length > 0 && <Notice tone={isOver('diskGB') ? 'warning' : 'info'}>{notes.join(' ')}</Notice>}
    </>
  )
}
