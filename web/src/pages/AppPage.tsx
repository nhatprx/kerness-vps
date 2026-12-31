import { useState } from 'react'
import { api, dateTime, duration, num, usePoll } from '../lib.ts'
import type { App, AppDeployment, Database, ProjectList } from '../types.ts'
import { ActionMenu, type Action } from '../ui/ActionMenu.tsx'
import { Button } from '../ui/Button.tsx'
import { ConfirmModal, type Confirmation } from '../ui/ConfirmModal.tsx'
import { LogModal } from '../ui/LogModal.tsx'
import { Loading, Notice } from '../ui/Notice.tsx'
import { Facts, Panel } from '../ui/Panel.tsx'
import { Status } from '../ui/Status.tsx'
import { Table, TwoLines } from '../ui/Table.tsx'
import { useAction } from '../ui/useAction.ts'
import { AppModal } from './AppForms.tsx'
import { Names } from './DomainParts.tsx'
import { OpenPortModal } from './OpenPort.tsx'
import { DeployKeyModal, type RepositoryKey } from './SiteForms.tsx'

const STATES = {
  waiting: { tone: 'info', text: 'Waiting' },
  building: { tone: 'info', text: 'Building…' },
  starting: { tone: 'info', text: 'Starting…' },
  ready: { tone: 'neutral', text: 'Ready' },
  failed: { tone: 'danger', text: 'Failed' },
} as const
const goesOn = ({ state }: AppDeployment) => state === 'waiting' || state === 'building' || state === 'starting'

export const DATABASES = { postgres: { name: 'PostgreSQL', variable: 'DATABASE_URL' }, mysql: { name: 'MySQL', variable: 'MYSQL_URL' }, redis: { name: 'Redis', variable: 'REDIS_URL' } } as const
const DATABASE_STATES = {
  making: { tone: 'info', text: 'Starting…' }, running: { tone: 'success', text: 'Running' }, failed: { tone: 'danger', text: 'Failed' }, deleting: { tone: 'info', text: 'Deleting…' },
} as const

function AppState({ app: { live, error, deployments: [last] } }: { app: App }) {
  if (last && goesOn(last)) return <Status tone="info">{last.state === 'waiting' ? 'Waiting to build' : STATES[last.state].text}</Status>
  if (error) return <Status tone="warning">{live ? 'Live, no access' : 'No access'}</Status>
  if (!last) return <Status tone="info">Checking…</Status>
  if (last.state === 'failed') return <Status tone={live ? 'warning' : 'danger'}>{live ? 'Live, last one failed' : 'Failed'}</Status>
  return <Status tone="success">Live</Status>
}

/** Zero is worth saying: nobody noticed. It is only sent when that is certain, and the rest is measured coarsely. */
const waitOf = ({ waitedMs }: AppDeployment) => waitedMs === null ? '–' : waitedMs === 0 ? 'None' : waitedMs < 1000 ? 'Under 1 s' : `${num(waitedMs / 1000, 1)} s`
const timeOf = ({ startedAt, finishedAt }: AppDeployment) => startedAt && finishedAt ? duration(Math.max(1, (finishedAt - startedAt) / 1000)) : '–'

/** Those of the private repositories. */
const keysOf = ({ repository, key, extra, extraKeys }: App): RepositoryKey[] =>
  [{ repository, key }, ...extra.map((one, i) => ({ repository: one.repository, key: extraKeys[i] ?? '' }))].filter(one => one.key !== '')

const RepositoryLink = ({ repository, branch }: { repository: string; branch: string }) =>
  <a href={`https://github.com/${repository}/tree/${branch}`} target="_blank" rel="noreferrer" className="underline decoration-line-strong underline-offset-2 hover:decoration-current">{repository}, {branch}</a>

/** What a project runs from GitHub, at `#projects/NAME`. For whoever may manage the project. */
export function AppPage({ project: name, isOwner = false }: { project: string; isOwner?: boolean }) {
  const path = `/projects/${name}/app`
  const { data: app, error, reload } = usePoll<App>(path, 3000)
  const { data: list } = usePoll<ProjectList>('/projects', 5000)
  const { run } = useAction()
  const [open, setOpen] = useState<'change' | 'output' | 'browser' | number | null>(null)
  const [keys, setKeys] = useState<RepositoryKey[]>([])
  const [confirmation, setConfirmation] = useState<Confirmation | null>(null)
  if (!app) return <Loading error={error} />

  const project = list?.projects.find(one => one.name === name)
  const isOff = project?.state === 'stopped'
  const isConnected = app.repository !== ''
  const [last] = app.deployments
  const allKeys = keysOf(app)
  const [firstKey, ...moreKeys] = keys
  const close = () => setOpen(null)
  /** Keys that are new have to go to GitHub before anything can happen. */
  const onSaved = async () => {
    const before = keysOf(app).map(({ key }) => key)
    await reload()
    const now = await api<App>(path)
    setKeys(keysOf(now).filter(({ key }) => !before.includes(key)))
    setOpen(null)
  }
  const deploy = () => { void run(() => api(`${path}/deploy`, 'POST'), app.extra.length > 0 ? 'The newest commits are built' : 'The newest commit is built').then(reload) }
  const remove = () => setConfirmation({
    title: `Remove the app from ${name}?`, button: 'Remove', isDanger: true, typeName: name,
    text: 'The app goes offline, and its versions, logs and variables are deleted. Databases and the data of the app stay in the project. The repository at GitHub stays as it is.',
    action: async () => { await api(path, 'DELETE', { confirm: name }); await reload() },
  })
  const actions: Action[] = [
    { name: 'Output of the app', onSelect: () => setOpen('output') },
    { name: 'Change', onSelect: () => setOpen('change') },
    ...(allKeys.length > 0 ? [{ name: allKeys.length > 1 ? 'Deploy keys' : 'Deploy key', onSelect: () => setKeys(allKeys) }] : []),
    { name: 'Remove', onSelect: remove },
  ]
  const actionsFor = ({ number, version, state, kept }: AppDeployment): Action[] => [
    ...(state === 'waiting' ? [] : [{ name: 'Log', onSelect: () => setOpen(number) }]),
    ...(kept && version !== app.live ? [{ name: 'Go back to this', onSelect: () => setConfirmation({
      title: `Go back to version ${version}?`, button: 'Go back',
      text: `It starts with the variables of now. Databases and data stay as they are.${app.follow ? ' The next push to GitHub replaces it.' : ''}`,
      action: async () => { await api(`${path}/version`, 'POST', { version }); await reload() },
    }) }] : []),
  ]
  return (
    <>
      {error && <Notice tone="danger">{error}</Notice>}
      {isOff && <Notice tone="warning">This project is stopped. Start it on the page <a href="#projects" className="underline underline-offset-2">Projects</a> to deploy.</Notice>}
      {app.error && !isOff && <Notice tone="warning">Cannot look for new commits: {app.error}</Notice>}
      {last?.state === 'failed' && <Notice tone="danger">
        Deployment {last.number} failed: {last.error}.{app.live ? ` The app stays at version ${app.live}.` : ''}{' '}
        <button type="button" className="underline underline-offset-2" onClick={() => setOpen(last.number)}>Open its log</button>
      </Notice>}
      {!isConnected ? (
        <Panel title="App from GitHub" className="shrink-0" footer={<Button look="primary" disabled={isOff} onClick={() => setOpen('change')}>Connect a repository</Button>}>
          <p className="max-w-180 text-mini text-text-secondary">Each push is built and started in this project. A <em>Dockerfile</em> or a <em>compose.yaml</em> is used when there is one. Most apps need neither. A website without a server of its own belongs on the page Sites.</p>
        </Panel>
      ) : (
        <Panel title={name} className="shrink-0" actions={<div className="flex items-center gap-2">
          <Button disabled={isOff} onClick={deploy}>Deploy now</Button>
          <ActionMenu label={`Actions for ${name}`} actions={actions} />
        </div>}>
          <Facts facts={[
            ['State', <AppState key="state" app={app} />],
            ['Address', <Address key="address" project={project} port={app.port} onOpen={isOwner && !isOff && app.live > 0 ? () => setOpen('browser') : undefined} />],
            app.extra.length === 0 ? ['Repository', <RepositoryLink key="repository" repository={app.repository} branch={app.branch} />] : ['Repositories', <ul key="repository">
              <li><RepositoryLink repository={app.repository} branch={app.branch} /></li>
              {app.extra.map(one => <li key={one.repository}><RepositoryLink repository={one.repository} branch={one.branch} /> in the folder {one.folder}</li>)}
            </ul>],
            ['New pushes', app.follow ? 'Deployed by themselves' : 'Wait for Deploy now'],
            ['Variables', [...app.env, ...app.added].join(', ') || 'None'],
          ]} />
        </Panel>
      )}
      <Databases list={app.databases} variables={app.added} isOff={isOff}
        onAdd={kind => { void run(() => api(`${path}/databases/${kind}`, 'PUT')).then(reload) }}
        onDelete={kind => setConfirmation({
          title: `Delete ${DATABASES[kind].name}?`, button: 'Delete', isDanger: true, typeName: kind,
          text: 'The database and all data in it are deleted for good. The app starts again without its variable.',
          action: async () => { await api(`${path}/databases/${kind}`, 'DELETE', { confirm: kind }); await reload() },
        })} />
      {isConnected && <Table label="Deployments" items={app.deployments} idOf={({ number }) => number} nameOf={({ number }) => `deployment ${number}`} actionsOf={actionsFor}
        empty={app.error ? `The first deployment starts when the VPS can read ${app.extra.length > 0 ? 'all repositories' : 'the repository'}.` : 'The first deployment starts in a moment.'}
        columns={[
          { name: 'Deployment', show: ({ number, version, commit, message }) => <TwoLines main={message || `Commit ${commit.slice(0, 7)}`}
            sub={`${number}, ${version === number ? `commit ${commit.slice(0, 7)}` : `version ${version} again`}`} /> },
          { name: 'State', width: 'w-32', show: one => one.version === app.live && one === app.deployments.find(({ version, state }) => version === app.live && state === 'ready')
            ? <Status tone="success">Live</Status> : <Status tone={STATES[one.state].tone}>{STATES[one.state].text}</Status> },
          { name: 'Started', width: 'w-40', show: ({ createdAt }) => dateTime(createdAt) },
          { name: 'Took', width: 'w-24', show: timeOf },
          { name: 'Visitors waited', width: 'w-28', show: waitOf },
        ]} />}
      {open === 'change' && <AppModal project={name} app={app} onSaved={onSaved} onClose={() => setOpen(now => (now === 'change' ? null : now))} />}
      {firstKey && <DeployKeyModal site={{ name, ...firstKey }} more={moreKeys} path={`${path}/deploy`} what="app" onReload={reload} onClose={() => setKeys([])} />}
      {open === 'browser' && <OpenPortModal project={name} port={app.port} onClose={close} />}
      {open === 'output' && <LogModal name={`the app of ${name}`} path={`${path}/output`} onClose={close} />}
      {typeof open === 'number' && <LogModal name={`deployment ${open}`} path={`${path}/log?deployment=${open}`} onClose={close} />}
      {confirmation && <ConfirmModal confirmation={confirmation} onClose={() => setConfirmation(null)} />}
    </>
  )
}

/** The names of the port that the app uses. Other ports of the project may be public for something else. */
function Address({ project, port, onOpen }: { project: ProjectList['projects'][number] | undefined; port: number; onOpen: (() => void) | undefined }) {
  if (!project) return '–'
  const names = project.publicPorts.filter(one => one.port === port).map(({ address, progress }) => ({ name: address, progress }))
  if (names.length > 0) return <Names names={names} />
  return (
    <>
      {onOpen && <><button type="button" className="underline underline-offset-2" onClick={onOpen}>Open in browser</button>, only for you. </>}
      {project.address
        ? <>To let others see it, choose <em>Publish</em> in the menu of the project on the page <a href="#projects" className="underline underline-offset-2">Projects</a>.</>
        : 'Others can see it when the VPS has a domain.'}
    </>
  )
}

interface DatabasesProps { list: Database[]; variables: string[]; isOff: boolean; onAdd: (kind: Database['kind']) => void; onDelete: (kind: Database['kind']) => void }

function Databases({ list, variables, isOff, onAdd, onDelete }: DatabasesProps) {
  const missing = (Object.keys(DATABASES) as Database['kind'][]).filter(kind => !list.some(one => one.kind === kind))
  return (
    <Panel title="Databases" className="shrink-0" actions={missing.length > 0 && <div className="flex flex-wrap gap-2">
      {missing.map(kind => <Button key={kind} disabled={isOff} onClick={() => onAdd(kind)}>Add {DATABASES[kind].name}</Button>)}
    </div>}>
      {list.length === 0 ? <p className="text-mini text-text-muted">Only this project can reach them. The app gets the address and the password in a variable.</p> : (
        <ul className="flex flex-col gap-3 text-mini">
          {list.map(({ kind, state, error }) => (
            <li key={kind} className="flex items-center gap-3">
              <div className="min-w-0 flex-1">
                <p>{DATABASES[kind].name} <Status tone={DATABASE_STATES[state].tone}>{DATABASE_STATES[state].text}</Status></p>
                <p className="text-micro wrap-anywhere whitespace-pre-line text-text-muted">{state === 'failed' ? error : variables.includes(DATABASES[kind].variable) ? `In the variable ${DATABASES[kind].variable}` : ' '}</p>
              </div>
              <ActionMenu label={`Actions for ${DATABASES[kind].name}`} actions={[
                ...(state === 'failed' ? [{ name: 'Try again', onSelect: () => onAdd(kind) }] : []),
                ...(state === 'running' || state === 'failed' ? [{ name: 'Delete', onSelect: () => onDelete(kind) }] : []),
              ]} />
            </li>
          ))}
        </ul>
      )}
    </Panel>
  )
}
