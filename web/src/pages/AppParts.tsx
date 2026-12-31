import { useState } from 'react'
import { api, dateTime, duration, num } from '../lib.ts'
import type { App, AppDeployment, Database } from '../types.ts'
import { ActionMenu, type Action } from '../ui/ActionMenu.tsx'
import { Button } from '../ui/Button.tsx'
import { ConfirmModal, type Confirmation } from '../ui/ConfirmModal.tsx'
import { LiveLog, LogModal } from '../ui/LogModal.tsx'
import { Notice } from '../ui/Notice.tsx'
import { Panel } from '../ui/Panel.tsx'
import { Status } from '../ui/Status.tsx'
import { Table, TwoLines } from '../ui/Table.tsx'
import { useAction } from '../ui/useAction.ts'
import type { RepositoryKey } from './SiteForms.tsx'

const STATES = {
  waiting: { tone: 'info', text: 'Waiting' },
  building: { tone: 'info', text: 'Building…' },
  starting: { tone: 'info', text: 'Starting…' },
  ready: { tone: 'neutral', text: 'Ready' },
  failed: { tone: 'danger', text: 'Failed' },
} as const

export const DATABASES = { postgres: { name: 'PostgreSQL', variable: 'DATABASE_URL' }, mysql: { name: 'MySQL', variable: 'MYSQL_URL' }, redis: { name: 'Redis', variable: 'REDIS_URL' } } as const
export type DatabaseKind = Database['kind']
const DATABASE_STATES = {
  making: { tone: 'info', text: 'Starting…' }, running: { tone: 'success', text: 'Running' }, failed: { tone: 'danger', text: 'Failed' }, deleting: { tone: 'info', text: 'Deleting…' },
} as const

/** Zero is worth saying: nobody noticed. It is only sent when that is certain, and the rest is measured coarsely. */
const waitOf = ({ waitedMs }: AppDeployment) => waitedMs === null ? '–' : waitedMs === 0 ? 'None' : waitedMs < 1000 ? 'Under 1 s' : `${num(waitedMs / 1000, 1)} s`
const timeOf = ({ startedAt, finishedAt }: AppDeployment) => startedAt && finishedAt ? duration(Math.max(1, (finishedAt - startedAt) / 1000)) : '–'

/** Those of the private repositories. */
export const keysOf = ({ repository, key, extra, extraKeys }: App): RepositoryKey[] =>
  [{ repository, key }, ...extra.map((one, i) => ({ repository: one.repository, key: extraKeys[i] ?? '' }))].filter(one => one.key !== '')

export const RepositoryLink = ({ repository, branch }: { repository: string; branch: string }) =>
  <a href={`https://github.com/${repository}/tree/${branch}`} target="_blank" rel="noreferrer" className="underline decoration-line-strong underline-offset-2 hover:decoration-current">{repository}, {branch}</a>

/** What a deployment does right now, with its log as it grows. */
export function Going({ number, state, path }: { number: number; state: 'waiting' | 'building' | 'starting'; path: string }) {
  if (state === 'waiting') return <Notice tone="info">Deployment {number} waits. The VPS builds one after the other, and databases start before their app.</Notice>
  return <Panel title={`Log of deployment ${number}`} className="shrink-0" bodyClass="" actions={<span role="status"><Status tone="info">{STATES[state].text}</Status></span>}><LiveLog path={path} /></Panel>
}

/** All versions of an app that were built or started, with what can be done with them. */
export function AppDeployments({ project, app, reload }: { project: string; app: App; reload: () => Promise<void> }) {
  const path = `/projects/${project}/app`
  const [logOf, setLogOf] = useState<number | null>(null)
  const [confirmation, setConfirmation] = useState<Confirmation | null>(null)
  const going = app.deployments.find(({ state }) => state === 'building' || state === 'starting') ?? app.deployments.find(({ state }) => state === 'waiting')
  const actionsFor = ({ number, version, state, kept }: AppDeployment): Action[] => [
    ...(state === 'waiting' ? [] : [{ name: 'Log', onSelect: () => setLogOf(number) }]),
    ...(kept && version !== app.live ? [{ name: 'Go back to this', onSelect: () => setConfirmation({
      title: `Go back to version ${version}?`, button: 'Go back',
      text: `It starts with the variables of now. Databases and data stay as they are.${app.follow ? ' The next push to GitHub replaces it.' : ''}`,
      action: async () => { await api(`${path}/version`, 'POST', { version }); await reload() },
    }) }] : []),
  ]
  return (
    <>
      {going && <Going key={going.number} number={going.number} state={going.state as 'waiting'} path={`${path}/log?deployment=${going.number}`} />}
      <Table label="Deployments" items={app.deployments} idOf={({ number }) => number} nameOf={({ number }) => `deployment ${number}`} actionsOf={actionsFor}
        empty={app.error ? `The first deployment starts when the VPS can read ${app.extra.length > 0 ? 'all repositories' : 'the repository'}.` : 'The first deployment starts in a moment.'}
        columns={[
          { name: 'Deployment', show: ({ number, version, commit, message }) => <TwoLines main={message || `Commit ${commit.slice(0, 7)}`}
            sub={`${number}, ${version === number ? `commit ${commit.slice(0, 7)}` : `version ${version} again`}`} /> },
          { name: 'State', width: 'w-32', show: one => one.version === app.live && one === app.deployments.find(({ version, state }) => version === app.live && state === 'ready')
            ? <Status tone="success">Live</Status> : <Status tone={STATES[one.state].tone}>{STATES[one.state].text}</Status> },
          { name: 'Started', width: 'w-40', show: ({ createdAt }) => dateTime(createdAt) },
          { name: 'Took', width: 'w-24', show: timeOf },
          { name: 'Visitors waited', width: 'w-28', show: waitOf },
        ]} />
      {logOf !== null && <LogModal name={`deployment ${logOf}`} path={`${path}/log?deployment=${logOf}`} isLive={going?.number === logOf} onClose={() => setLogOf(null)} />}
      {confirmation && <ConfirmModal confirmation={confirmation} onClose={() => setConfirmation(null)} />}
    </>
  )
}

/** The databases of a machine. They work without an app too. */
export function Databases({ project, app: { databases: list, added: variables, repository }, isOff, reload }: { project: string; app: App; isOff: boolean; reload: () => Promise<void> }) {
  const path = `/projects/${project}/app/databases`
  const { run } = useAction()
  const [confirmation, setConfirmation] = useState<Confirmation | null>(null)
  const missing = (Object.keys(DATABASES) as DatabaseKind[]).filter(kind => !list.some(one => one.kind === kind))
  const onAdd = (kind: DatabaseKind) => { void run(() => api(`${path}/${kind}`, 'PUT')).then(reload) }
  const onDelete = (kind: DatabaseKind) => setConfirmation({
    title: `Delete ${DATABASES[kind].name}?`, button: 'Delete', isDanger: true, typeName: kind,
    text: 'The database and all data in it are deleted for good. The app starts again without its variable.',
    action: async () => { await api(`${path}/${kind}`, 'DELETE', { confirm: kind }); await reload() },
  })
  return (
    <Panel title="Databases" className="shrink-0" actions={missing.length > 0 && <div className="flex flex-wrap gap-2">
      {missing.map(kind => <Button key={kind} disabled={isOff} onClick={() => onAdd(kind)}>Add {DATABASES[kind].name}</Button>)}
    </div>}>
      <div className="flex flex-col gap-4 text-mini">
        {list.length > 0 && <ul className="flex flex-col gap-3">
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
        </ul>}
        <p className="text-text-muted">Only this instance can reach them. {repository ? 'The app gets' : 'An app from GitHub gets'} the address and the password in a variable.</p>
      </div>
      {confirmation && <ConfirmModal confirmation={confirmation} onClose={() => setConfirmation(null)} />}
    </Panel>
  )
}
