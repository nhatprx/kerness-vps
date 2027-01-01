import { useState } from 'react'
import { api, dateTime, num, usePoll } from '../lib.ts'
import type { App, DomainState, Me, OwnDomain, Project, ProjectList, Site } from '../types.ts'
import { ActionMenu } from '../ui/ActionMenu.tsx'
import { Button, buttonClass } from '../ui/Button.tsx'
import { ConfirmModal, type Confirmation } from '../ui/ConfirmModal.tsx'
import { Figures } from '../ui/Figures.tsx'
import { LogModal } from '../ui/LogModal.tsx'
import { Loading, Notice } from '../ui/Notice.tsx'
import { Facts, Panel } from '../ui/Panel.tsx'
import { usage } from '../ui/usage.ts'
import { useAction } from '../ui/useAction.ts'
import { AppModal, configOf } from './AppForms.tsx'
import { AppDeployments, Databases, keysOf, RepositoryLink } from './AppParts.tsx'
import { CopyForAgent } from './CopyForAgent.tsx'
import { Names, ProgressNotes } from './DomainParts.tsx'
import { InstanceFrame, NoInstance, PublishHint, Setting, Settings, tabOf, type Tab } from './InstanceFrame.tsx'
import { healthOfProject, namesOfProject, projectStateOf, useHealth } from './InstanceParts.tsx'
import { InstanceStats } from './InstanceStats.tsx'
import { OwnDomains } from './OwnDomains.tsx'
import { useProjectActions } from './ProjectActions.tsx'
import { DomainsPanel } from './ProjectDomains.tsx'
import { DeployKeyModal, type RepositoryKey } from './SiteForms.tsx'
import { PeopleWithRights } from './Sharing.tsx'
import { SnapshotsTab } from './SnapshotsTab.tsx'
import { TerminalPage } from './TerminalPage.tsx'
import { VariablesPanel } from './VariablesPanel.tsx'

interface PageProps { name: string; tab: string; me: Me; hasPool?: boolean }

/** A machine, or the app in it, at `#projects/NAME`. */
export function ProjectPage({ name, tab, me, hasPool = false }: PageProps) {
  const { data: list, error, reload } = usePoll<ProjectList>('/projects', 4000)
  const { data: sites } = usePoll<Site[]>('/sites', 30_000)
  const { data: web, reload: reloadWeb } = usePoll<DomainState>('/domains', 5000)
  const { data: own } = usePoll<OwnDomain[]>('/own-domains', 5000)
  const health = useHealth()?.find(one => one.kind === 'project' && one.name === name)?.health
  const actions = useProjectActions({ me, hasPool, list, sites, web, reload, reloadWeb })
  if (!list) return <Loading error={error} />
  const project = list.projects.find(one => one.name === name)
  if (!project) return <><NoInstance name={name} />{actions.modals}</>
  const shared = { project, me, health: healthOfProject(project, health), image: list.images.find(({ id }) => id === project.image)?.label ?? project.image, names: namesOfProject(project, web, own) }
  return (
    <>
      {error && <Notice tone="danger">{error}</Notice>}
      {actions.mayManage(project) ? <Managed {...shared} tab={tab} hasPool={hasPool} web={web} actions={actions} reloadWeb={reloadWeb} /> : <Viewed {...shared} tab={tab} />}
      {actions.modals}
    </>
  )
}

interface Shared { project: Project; me: Me; health: Parameters<typeof InstanceFrame>[0]['health']; image: string; names: ReturnType<typeof namesOfProject> }

/** For somebody who may only look. */
function Viewed({ project, me, health, image, names, tab: wanted }: Shared & { tab: string }) {
  const tabs: Tab[] = ['overview', 'stats']
  const tab = tabOf(wanted, tabs)
  return (
    <InstanceFrame instance={{ kind: 'project', name: project.name }} type={project.app ? 'App' : 'Machine'} state={projectStateOf(project)} health={health} tabs={tabs} tab={tab}>
      {tab === 'stats' ? <InstanceStats project={project.name} isOwner={me.isOwner} /> : <Overview project={project} me={me} image={image} names={names} app={null} />}
    </InstanceFrame>
  )
}

interface ManagedProps extends Shared { tab: string; hasPool: boolean; web: DomainState | null; actions: ReturnType<typeof useProjectActions>; reloadWeb: () => Promise<void> }

function Managed({ project, me, health, image, names, tab: wanted, hasPool, web, actions, reloadWeb }: ManagedProps) {
  const { name, state, busy } = project
  const { isOwner } = me
  const path = `/projects/${name}/app`
  const { data: app, error, reload } = usePoll<App>(path, 3000)
  const { run } = useAction()
  const [open, setOpen] = useState<'change' | 'output' | null>(null)
  const [keys, setKeys] = useState<RepositoryKey[]>([])
  const [confirmation, setConfirmation] = useState<Confirmation | null>(null)
  if (!app) return <Loading error={error} />

  const isOff = state === 'stopped', isRunning = state === 'running'
  const hasApp = app.repository !== '' && !app.draft
  const isOwn = actions.isOwn(project)
  const tabs: Tab[] = ['overview', ...(hasApp ? ['deployments', 'variables'] as const : []), 'databases', ...(isOwn ? ['domains'] as const : []), 'stats',
    ...(isRunning ? ['terminal'] as const : []), ...(isOwner ? ['snapshots'] as const : []), 'settings']
  const tab = tabOf(wanted, tabs)
  const [last] = app.deployments
  const allKeys = keysOf(app)
  const [firstKey, ...moreKeys] = keys
  /** Keys that are new have to go to GitHub before anything can happen. */
  const onSaved = async () => {
    const before = allKeys.map(({ key }) => key)
    await reload()
    const now = await api<App>(path)
    setKeys(keysOf(now).filter(({ key }) => !before.includes(key)))
    setOpen(null)
  }
  const saveVariables = async (env: Record<string, string | null>) => { await api(path, 'PUT', { ...configOf(app), env }); await reload() }
  const deploy = () => { void run(() => api(`${path}/deploy`, 'POST'), app.extra.length > 0 ? 'The newest commits are built' : 'The newest commit is built').then(reload) }
  const removeApp = () => setConfirmation({
    title: `Remove the app from ${name}?`, button: 'Remove', isDanger: true, typeName: name,
    text: 'The app goes offline, and its versions, logs and variables are deleted. Databases and the data of the app stay in the instance, which goes on as a machine. The repository at GitHub stays as it is.',
    action: async () => { await api(path, 'DELETE', { confirm: name }); await reload() },
  })
  const goOn = <a href={`#instances/new/${name}`} className={buttonClass('primary')}>{app.draft ? 'Finish the setup' : 'Connect a repository'}</a>
  const isPrivate = names?.length === 0
  const publishHint = hasApp && app.live > 0 && isPrivate && actions.mayPublish(project) && project.address !== ''
    && <PublishHint what={<>The app runs. Nobody can open it from the internet yet. Publish it at <span className="text-text wrap-anywhere">{project.address}</span> when it is ready.</>} onPublish={() => actions.publish(project)} />
  return (
    <InstanceFrame instance={{ kind: 'project', name }} type={app.repository ? 'App' : 'Machine'} state={projectStateOf(project)} health={health} tabs={tabs} tab={tab}
      actions={!busy && <>

        {isOff && <Button look="primary" onClick={() => actions.start(name)}>Start</Button>}
        {hasApp && !isOff && <Button onClick={deploy}>Deploy now</Button>}
        {hasApp && !isOff && <Button onClick={() => setOpen('output')}>Output of the app</Button>}
        <ActionMenu label={`Actions for ${name}`} actions={actions.actionsOf(project, true)} />
      </>}>
      {error && <Notice tone="danger">{error}</Notice>}
      {app.draft && <Notice tone="warning">The setup of this app was not finished, so nothing is built yet. What was typed is saved.</Notice>}
      {isOff && !busy && tab !== 'stats' && <Notice tone="warning">This instance is stopped. {hasApp ? 'Start it to deploy or to open the app.' : 'Start it to use it.'}</Notice>}
      {app.error && !isOff && <Notice tone="warning">
        Cannot look for new commits: {app.error}{allKeys.length > 0 && <>. <button type="button" className="underline underline-offset-2" onClick={() => setKeys(allKeys)}>Show the deploy key{allKeys.length > 1 ? 's' : ''}</button></>}
      </Notice>}
      {last?.state === 'failed' && (tab === 'overview' || tab === 'deployments') && <Failed app={app} path={path} />}
      {tab === 'overview' && <>
        {publishHint}
        <Overview project={project} me={me} image={image} names={names} app={app} action={hasApp ? undefined : goOn} />
      </>}
      {tab === 'deployments' && <>{publishHint}<AppDeployments project={name} app={app} reload={reload} /></>}
      {tab === 'variables' && <VariablesPanel stored={app.env} added={app.added} placeholder="API_KEY" onSave={saveVariables}
        hint="The app starts again with the new values. Nobody can read them in the dashboard again, but whoever can open a terminal in this instance or push to the repository can." />}
      {tab === 'databases' && <Databases project={name} app={app} isOff={isOff} reload={reload} />}
      {tab === 'domains' && (isOwner ? web && <DomainsPanel target={{ project: name }} state={web} onChanged={reloadWeb} />
        : <Panel title="Domains" className="shrink-0"><div className="max-w-180 text-mini text-text-secondary"><OwnDomains project={name} /></div></Panel>)}
      {tab === 'stats' && <InstanceStats project={name} isOwner={isOwner} />}
      {tab === 'terminal' && <TerminalPage key={name} project={name} />}
      {tab === 'snapshots' && <SnapshotsTab project={name} />}
      {tab === 'settings' && <Settings>
        {isOwn && <Setting title="Resources" action={<Button disabled={!!busy} onClick={() => actions.change(project)}>Change resources</Button>}>
          At most {num(project.limits.cpu)} CPU, {num(project.limits.memoryGB)} GB of RAM and {num(project.limits.diskGB)} GB of disk. A change works at once.
        </Setting>}
        <Setting title="App from GitHub" action={!hasApp ? goOn : <>
          {allKeys.length > 0 && <Button onClick={() => setKeys(allKeys)}>{allKeys.length > 1 ? 'Deploy keys' : 'Deploy key'}</Button>}
          <Button onClick={() => setOpen('change')}>Change the app</Button>
          <Button disabled={isOff && app.deployments.length > 0} onClick={removeApp}>Remove the app</Button>
        </>}>
          {hasApp ? <>{app.repository}, branch {app.branch}{app.folder !== '.' && `, folder ${app.folder}`}. {app.follow ? 'Each push is deployed by itself.' : 'New pushes wait for Deploy now.'}</>
            : app.draft ? `${app.repository} is chosen, but the setup is not finished.` : 'Nothing from GitHub runs here. Each push can be built and started by itself.'}
        </Setting>
        <Setting title="AI coding agent" action={<CopyForAgent project={name} />}>An agent such as Claude Code can deploy here with a <a href="#keys" className="text-text underline underline-offset-2">key</a> of yours. This text tells it how.</Setting>
        {isOwner && (project.pool || hasPool) && <Setting title="Agent Pool" action={<Button disabled={!!busy} onClick={() => actions.changePool(project)}>{project.pool ? 'Stop using Agent Pool' : 'Use Agent Pool'}</Button>}>
          {project.pool ? 'Programs in this instance can use your Claude and Codex accounts.' : 'Programs in this instance cannot use your Claude and Codex accounts.'}
        </Setting>}
        {isOwn && <Setting title="Delete" action={<Button look="danger" disabled={!!busy} onClick={() => actions.remove(project)}>Delete instance</Button>}>The machine and all data in it are deleted for good.</Setting>}
      </Settings>}
      {tab === 'settings' && isOwner && <PeopleWithRights kind="project" name={name} owner={project.owner} />}
      {open === 'change' && <AppModal project={name} app={app} onSaved={onSaved} onClose={() => setOpen(now => (now === 'change' ? null : now))} />}
      {firstKey && <DeployKeyModal site={{ name, ...firstKey }} more={moreKeys} path={`${path}/deploy`} what="app" onReload={reload} onClose={() => setKeys([])} />}
      {open === 'output' && <LogModal name={`the app of ${name}`} path={`${path}/output`} onClose={() => setOpen(null)} />}
      {confirmation && <ConfirmModal confirmation={confirmation} onClose={() => setConfirmation(null)} />}
    </InstanceFrame>
  )
}

/** Why the newest deployment failed, and the way to its log. */
function Failed({ app, path }: { app: App; path: string }) {
  const [isOpen, setIsOpen] = useState(false)
  const last = app.deployments[0]!
  return (
    <>
      <Notice tone="danger">
        Deployment {last.number} failed: {last.error}.{app.live ? ` The app stays at version ${app.live}.` : ''}{' '}
        <button type="button" className="underline underline-offset-2" onClick={() => setIsOpen(true)}>Open its log</button>
      </Notice>
      {isOpen && <LogModal name={`deployment ${last.number}`} path={`${path}/log?deployment=${last.number}`} onClose={() => setIsOpen(false)} />}
    </>
  )
}

const GB = 1024 ** 3

/** `app` is null for somebody who may only look. */
function Overview({ project: { limits, usage: used, ip, owner, createdAt, pool, app: summary }, me, image, names, app, action }: Omit<Shared, 'health'> & { app: App | null; action?: React.ReactNode }) {
  const share = (label: string, bytes: number | null | undefined, limit: number) =>
    usage(label, bytes == null ? undefined : (bytes / (limit * GB)) * 100, `At most ${num(limit)} GB`, bytes == null ? undefined : `${num(bytes / GB, 1)} GB`)
  return (
    <>
      <Figures label="What it uses now" figures={[usage('CPU', used?.cpu, `At most ${num(limits.cpu)} CPU`), share('RAM', used?.memory, limits.memoryGB), share('Disk', used?.disk, limits.diskGB)]} />
      <Panel title="Overview" className="shrink-0" actions={action}>
        <Facts facts={[
          ['Address', !names ? '–' : names.length > 0 ? <Names key="names" names={names} /> : <span key="names"><Names names={[]} /> Nobody can open it from the internet.</span>],
          ...(app?.repository ? [app.extra.length === 0 ? ['Repository', <RepositoryLink key="repository" repository={app.repository} branch={app.branch} />] satisfies [string, React.ReactNode] : ['Repositories', <ul key="repository">
            <li><RepositoryLink repository={app.repository} branch={app.branch} /></li>
            {app.extra.map(one => <li key={one.repository}><RepositoryLink repository={one.repository} branch={one.branch} /> in the folder {one.folder}</li>)}
          </ul>] satisfies [string, React.ReactNode]] : []),
          ...(app?.live ? [['Live version', `${app.live}, port ${app.port}`] satisfies [string, React.ReactNode]] : []),
          ['Runs on', `${image}${summary ? ', in a machine of its own' : ''}`],
          ...(ip ? [['IP address', `${ip}, only inside this instance`] satisfies [string, React.ReactNode]] : []),
          ...(me.isOwner && owner ? [['Person', owner === 'owner' ? 'You' : owner] satisfies [string, React.ReactNode]] : []),
          ...(pool ? [['Agent Pool', 'Can use your accounts'] satisfies [string, React.ReactNode]] : []),
          ...(createdAt > 0 ? [['Created', dateTime(createdAt)] satisfies [string, React.ReactNode]] : []),
        ]} />
      </Panel>
      {names && <ProgressNotes names={names} />}
    </>
  )
}
