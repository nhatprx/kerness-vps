import { useState } from 'react'
import { api, bytes, num, usePoll } from '../lib.ts'
import type { Allowance, DomainState, Me, OwnDomain, Project, ProjectList, Site, Verb } from '../types.ts'
import type { Action } from '../ui/ActionMenu.tsx'
import { Button } from '../ui/Button.tsx'
import { ConfirmModal, type Confirmation } from '../ui/ConfirmModal.tsx'
import { Figures, Meter, toneOf } from '../ui/Figures.tsx'
import { Loading, Notice } from '../ui/Notice.tsx'
import { Status } from '../ui/Status.tsx'
import { Table, TwoLines } from '../ui/Table.tsx'
import { useToast } from '../ui/toast.tsx'
import { useAction } from '../ui/useAction.ts'
import { overOf } from './Ceilings.tsx'
import { Names } from './DomainParts.tsx'
import { OwnDomainsModal } from './OwnDomains.tsx'
import { ProjectKeyModal } from './PoolShare.tsx'
import { DomainsModal } from './ProjectDomains.tsx'
import { canGrow, isEnough, leftOf, LimitsModal, NewProjectModal, roomFor, sumOf } from './ProjectForms.tsx'
import { OpenPortModal } from './OpenPort.tsx'
import { PublishModal } from './Publish.tsx'
import { UploadModal } from './Upload.tsx'

const STATES = {
  running: { tone: 'success', text: 'Running' },
  stopped: { tone: 'neutral', text: 'Stopped' },
  other: { tone: 'warning', text: 'Unknown' },
} as const

/** The server only sends the projects that `me` may see, and refuses all that is not offered here. */
export function ProjectsPage({ me: { name: myName, isOwner, rights, limits: allowed }, hasPool = false }: { me: Me; hasPool?: boolean }) {
  const { data, error, reload } = usePoll<ProjectList>('/projects', 5000)
  const { data: web, error: webError, reload: reloadWeb } = usePoll<DomainState>('/domains', 5000)
  const { data: own } = usePoll<OwnDomain[]>('/own-domains', 5000)
  const { data: sites } = usePoll<Site[]>('/sites', 10_000)
  const { run } = useAction()
  const toast = useToast()
  const [isCreating, setIsCreating] = useState(false)
  const [changing, setChanging] = useState<Project | null>(null)
  const [naming, setNaming] = useState<string | null>(null)
  const [publishing, setPublishing] = useState<string | null>(null)
  const [uploading, setUploading] = useState<string | null>(null)
  const [opening, setOpening] = useState<string | null>(null)
  const [confirmation, setConfirmation] = useState<Confirmation | null>(null)
  /** Of a project that just got Agent Pool. The server shows it only once. */
  const [poolKey, setPoolKey] = useState<{ project: string; value: string } | null>(null)
  if (!data) return <Loading error={error} />
  const isMine = ({ owner }: Project) => !isOwner && owner !== '' && owner === myName
  /** Set for somebody who may have projects of their own. */
  const allowance = !isOwner && allowed && allowed.projects > 0 ? allowed : null
  // From the list and not from `used` of the person, which is older right after a project was created.
  const used = sumOf(data.projects.filter(isMine), sites?.filter(({ owner }) => owner === myName))
  const left = allowance && leftOf(allowance, used)
  const canCreate = isOwner || (!!left && isEnough(left))

  /** Does not wait: the work can take minutes, and the list shows it as `busy`. */
  const start = (path: string, method: string, body: unknown) => {
    void run(async () => {
      const { note } = await api<{ note?: string }>(path, method, body)
      if (note) toast(note)
    }).then(reload)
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
    // The rights of the person are a little older than the list, so a new project of their own may not be in there yet.
    if (busy) return []
    const statistics = { name: 'Statistics', onSelect: () => { location.hash = `projects/${name}/stats` } }
    if (!(isOwner || isMine(project) || rights[name] === 'manage')) return [statistics]
    const limits = { name: 'Change resources', onSelect: () => setChanging(project) }
    const domains = { name: 'Domains', onSelect: () => setNaming(name) }
    const changePool = { name: project.pool ? 'Stop using Agent Pool' : 'Use Agent Pool', onSelect: () => askPool(project) }
    const publish = project.canPublish && (isOwner || project.address) ? [{ name: 'Publish', onSelect: () => setPublishing(name) }] : []
    const app = { name: 'App and databases', onSelect: () => { location.hash = `projects/${name}` } }
    const isOwn = isOwner || isMine(project)
    const settings = [...(isOwner && state === 'running' ? [{ name: 'Open in browser', onSelect: () => setOpening(name) }] : []), ...publish, ...(isOwn ? [limits, domains] : []), ...(isOwner && (project.pool || hasPool) ? [changePool] : [])]
    const remove = { name: 'Delete', onSelect: () => ask({
      title: `Delete project ${name}?`, button: 'Delete', isDanger: true, typeName: name,
      text: 'This Linux machine and all data in it are deleted for good. This cannot be undone.',
    }, () => start(`/projects/${name}`, 'DELETE', { confirm: name })) }
    if (state === 'stopped') return [statistics, app, ...settings, { name: 'Start', onSelect: () => setState(name, 'start') }, ...(isOwn ? [remove] : [])]
    return [
      ...(state === 'running' ? [{ name: 'Terminal', onSelect: () => { location.hash = `terminal/${name}` } }, { name: 'Upload files', onSelect: () => setUploading(name) }] : []),
      statistics,
      app,
      ...settings,
      { name: 'Restart', onSelect: () => ask({ title: `Restart ${name}?`, text: 'All apps in this project are interrupted for a moment.', button: 'Restart' }, () => setState(name, 'restart')) },
      { name: 'Stop', onSelect: () => ask({ title: `Stop ${name}?`, text: 'All apps in this project stop until you start it again. The data is kept.', button: 'Stop' }, () => setState(name, 'stop')) },
      ...(isOwn ? [remove] : []),
    ]
  }
  /** As it is now, because its ports change while the form is open. */
  const shown = data.projects.find(({ name }) => name === publishing)
  const lost = web?.domains.filter(({ project }) => project && !data.projects.some(({ name }) => name === project)) ?? []
  const isShared = isOwner && data.projects.some(({ owner }) => owner && owner !== 'owner')
  const create = <Button look="primary" disabled={!canCreate} onClick={() => setIsCreating(true)}>Create project</Button>
  return (
    <>
      <div className="flex shrink-0 items-center justify-between gap-3">
        <p className="max-w-180 text-mini text-text-secondary">Each project is a small Linux machine of its own, with its own CPU, RAM, disk and network. It cannot reach other projects.</p>
        {(isOwner || allowance) && data.projects.length > 0 && create}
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
      {allowance && <OwnAllowance allowed={allowance} used={used} />}
      {left && !canCreate && <Notice tone="info">You have used what you were given, so there is no room for another project. Make one smaller, delete a project or a site, or ask the owner of the VPS for more.</Notice>}
      <Table label="Project" items={data.projects} idOf={({ name }) => name} nameOf={({ name }) => name} actionsOf={actionsOf}
        empty={!isOwner && !allowance ? 'No project is shared with you yet. Ask the owner of the VPS.' : <div className="flex flex-col items-center gap-3">
          <p className="text-small text-text">No projects yet</p>
          <p className="max-w-110">Create one project per app to keep them apart. If one project breaks, the others keep running.</p>
          {create}
        </div>}
        columns={[
          { name: 'Project', show: ({ name, image, pool }) => <TwoLines main={name} sub={`${data.images.find(({ id }) => id === image)?.label ?? image}${pool ? ', uses Agent Pool' : ''}`} /> },
          ...(isShared ? [{ name: 'Person', width: 'w-20', show: ({ owner }: Project) => (owner === 'owner' ? 'You' : owner || '–') }] : []),
          { name: 'State', width: 'w-28', show: ({ state, busy, ip }) => (
            <div><Status tone={busy ? 'info' : STATES[state].tone}>{busy ? `${busy}…` : STATES[state].text}</Status>{ip && <span title="IP address, only inside this project" className="block text-micro text-text-muted">{ip}</span>}</div>
          ) },
          // Without the domains nobody knows whether it is private.
          { name: 'Address', width: 'w-48', show: ({ name, isPublic, publicPorts }) => web
            ? <Names names={[...web.domains.filter(({ project }) => project === name), ...(own ?? []).filter(({ project }) => project === name), ...(isPublic ? publicPorts.map(({ address, progress }) => ({ name: address, progress })) : [])]} /> : '–' },
          { name: 'CPU', width: 'w-30', show: ({ limits, usage }) => <Share label="CPU" percent={usage?.cpu} text={usage ? `${num(usage.cpu)}% of ${limits.cpu} CPU` : `${limits.cpu} CPU`} /> },
          { name: 'RAM', width: 'w-30', show: ({ limits, usage }) => <Size label="RAM" used={usage?.memory} limitGB={limits.memoryGB} /> },
          { name: 'Disk', width: 'w-30', show: ({ limits, usage }) => <Size label="Disk" used={usage?.disk} limitGB={limits.diskGB} /> },
        ]} />
      {isCreating && <NewProjectModal list={data} capacity={left ?? data.capacity} left={left ?? undefined} onClose={() => setIsCreating(false)} onCreate={project => { setIsCreating(false); start('/projects', 'POST', project) }} />}
      {changing && <LimitsModal project={changing} capacity={left ? roomFor(changing, left) : data.capacity} list={data} onClose={() => setChanging(null)} onSaved={reload} />}
      {naming && !isOwner && <OwnDomainsModal project={naming} onClose={() => setNaming(null)} />}
      {naming && isOwner && web && <DomainsModal target={{ project: naming }} state={web} onChanged={reloadWeb} onClose={() => setNaming(null)} />}
      {shown && <PublishModal project={shown} onChanged={async () => { await Promise.all([reload(), reloadWeb()]) }} onClose={() => setPublishing(null)} />}
      {opening && <OpenPortModal project={opening} onClose={() => setOpening(null)} />}
      {uploading && <UploadModal project={uploading} onClose={() => setUploading(null)} />}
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

/** What the own projects and sites of a developer may use, of what they may. */
function OwnAllowance({ allowed, used }: { allowed: Allowance; used: Allowance }) {
  const figure = (name: string, key: keyof Allowance, unit = '') => ({
    name, value: `${num(used[key])} / ${num(allowed[key])}${unit}`, percent: allowed[key] > 0 ? (used[key] / allowed[key]) * 100 : 0, detail: `${num(Math.max(0, allowed[key] - used[key]))}${unit} left`,
  })
  return <Figures label="What you may use" figures={[figure('Your projects and sites', 'projects'), figure('CPU', 'cpu', ' CPU'), figure('RAM', 'memoryGB', ' GB'), figure('Disk', 'diskGB', ' GB')]} />
}

/** What all projects together use of the VPS, and the most that they may use. */
function Promised({ data: { projects, capacity } }: { data: ProjectList }) {
  const most = sumOf(projects)
  const over = overOf(most, capacity)
  const cpu = projects.reduce((sum, { limits, usage }) => sum + (usage ? usage.cpu * limits.cpu / 100 : 0), 0)
  const memory = projects.reduce((sum, { usage }) => sum + (usage?.memory ?? 0), 0) / 1024 ** 3
  const isFull = capacity.diskFreeGB < capacity.diskGB / 10
  const figure = (name: string, used: number, all: number, unit: string, detail: string) =>
    ({ name, detail, percent: all > 0 ? (used / all) * 100 : 0, value: `${num(used, 1)} / ${num(all)} ${unit}` })
  return (
    <>
      <Figures label="What the projects use of the VPS" figures={[
        figure('CPU in use', cpu, capacity.cpu, 'CPU', `At most ${num(most.cpu)} CPU, all limits together`),
        figure('RAM in use', memory, capacity.memoryGB, 'GB',
          `At most ${num(most.memoryGB)} GB, all limits together${canGrow(capacity) ? `. The VPS has ${num(capacity.memoryNowGB, 1)} GB now, and gets more when it needs it` : ''}`),
        { ...figure('Disk in use', capacity.diskGB - capacity.diskFreeGB, capacity.diskGB, 'GB', `At most ${num(most.diskGB)} GB, all limits together. ${num(capacity.diskFreeGB)} GB are free`),
          ...(isFull && { note: { tone: 'danger' as const, text: 'Nearly full' } }) },
      ]} />
      {isFull && <Notice tone="danger">Only {num(capacity.diskFreeGB)} GB of the disk for projects are free. When it is full, no project can write any more data.</Notice>}
      {over && <Notice tone="info">Together, the projects may use up to {over}, which is more than the VPS has. That is fine: a limit is the most that a project can use, and what it leaves unused is free for the others. If all need it at the same time, they slow down, run short of RAM, or cannot write any more data.</Notice>}
    </>
  )
}
