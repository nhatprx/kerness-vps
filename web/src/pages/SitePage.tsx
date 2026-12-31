import { useState, type ReactNode } from 'react'
import { api, bytes, dateTime, duration, usePoll } from '../lib.ts'
import type { Deployment, DomainState, Me, Site } from '../types.ts'
import type { Action } from '../ui/ActionMenu.tsx'
import { ActionMenu } from '../ui/ActionMenu.tsx'
import { Button } from '../ui/Button.tsx'
import { ConfirmModal, type Confirmation } from '../ui/ConfirmModal.tsx'
import { LogModal } from '../ui/LogModal.tsx'
import { Loading, Notice } from '../ui/Notice.tsx'
import { Facts, Panel } from '../ui/Panel.tsx'
import { Status } from '../ui/Status.tsx'
import { Table, TwoLines } from '../ui/Table.tsx'
import { DomainLink, ProgressNotes } from './DomainParts.tsx'
import { useOpenTab } from './openTab.ts'
import { canPreview, previewOf, SiteState, useSiteActions } from './SiteParts.tsx'

const STATES = {
  waiting: { tone: 'info', text: 'Waiting' },
  building: { tone: 'info', text: 'Building…' },
  ready: { tone: 'neutral', text: 'Ready' },
  failed: { tone: 'danger', text: 'Failed' },
} as const

const timeOf = ({ startedAt, finishedAt }: Deployment) => startedAt && finishedAt ? duration(Math.max(1, (finishedAt - startedAt) / 1000)) : '–'

/** One site with its deployments. */
export function SitePage({ name, me }: { name: string; me: Me }) {
  const { data, error, reload } = usePoll<Site[]>('/sites', 3000)
  const { data: web, reload: reloadWeb } = usePoll<DomainState>('/domains', 5000)
  const [logOf, setLogOf] = useState<number | null>(null)
  const [confirmation, setConfirmation] = useState<Confirmation | null>(null)
  const { isOpening, openTab } = useOpenTab()
  const { actionsOf, modals } = useSiteActions({ me, sites: data, web, reload, reloadWeb, onDeleted: () => { location.hash = 'sites' } })
  if (!data) return <Loading error={error} />
  const site = data.find(one => one.name === name)
  if (!site) return <Notice tone="warning">There is no site named {name}. <a href="#sites" className="underline underline-offset-2">See all sites</a></Notice>

  const domains = web?.domains.filter(domain => domain.site === name) ?? []
  const [last] = site.deployments
  const { canManage } = site
  const isPreviewed = me.isOwner && canPreview()
  const actionsFor = ({ number, state, kept }: Deployment): Action[] => !canManage ? [] : [
    ...(state === 'waiting' ? [] : [{ name: 'Log', onSelect: () => setLogOf(number) }]),
    ...(kept && number !== site.live ? [{ name: 'Make live', onSelect: () => setConfirmation({
      title: `Go to deployment ${number}?`, button: 'Make live', text: 'Visitors see this deployment at once. The next push to GitHub replaces it.',
      action: async () => { await api(`/sites/${name}/live`, 'POST', { deployment: number }); await reload() },
    }) }] : []),
  ]
  return (
    <>
      {error && <Notice tone="danger">{error}</Notice>}
      {site.error && <Notice tone="warning">Cannot look for new commits: {site.error}</Notice>}
      {last?.state === 'failed' && <Notice tone="danger">
        Deployment {last.number} failed{last.error && `: ${last.error}`}.{site.live ? ' Visitors still see the one before it.' : ''}{' '}
        {canManage && <button type="button" className="underline underline-offset-2" onClick={() => setLogOf(last.number)}>Open its log</button>}
      </Notice>}
      <Panel title={name} className="shrink-0" actions={<div className="flex items-center gap-2">
        <Button onClick={() => { location.hash = `sites/${name}/stats` }}>Statistics</Button>
        {isPreviewed && site.live > 0 && <Button disabled={isOpening} onClick={() => openTab(previewOf(name))}>Open preview</Button>}
        <ActionMenu label={`Actions for ${name}`} actions={actionsOf(site)} />
      </div>}>
        <Facts facts={[
          ['State', <SiteState key="state" site={site} />],
          ['Address', domains.length > 0 ? domains.map(domain => <DomainLink key={domain.name} domain={domain} />)
            : !site.live ? 'None yet' : !me.isOwner ? 'Private. Publish the site to open it.' : `Private. ${canPreview() ? 'Only you can see the site, with Open preview.' : 'Only you can see the site, on a computer with VPS Connect.'}`],
          ['Disk', `${bytes(site.deployments.reduce((sum, { size, kept }) => sum + (kept ? size : 0), 0), 0)} for the versions that are kept`],
          ...(canManage ? [['Repository', <a key="repository" href={`https://github.com/${site.repository}/tree/${site.branch}`} target="_blank" rel="noreferrer" className="underline decoration-line-strong underline-offset-2 hover:decoration-current">{site.repository}, {site.branch}</a>],
          ['Build command', site.command || 'None. The files are published as they are.'],
          ['Output folder', site.output === '.' ? 'The whole repository' : site.output]] satisfies [string, ReactNode][] : []),
        ]} />
      </Panel>
      <ProgressNotes names={domains} />
      <Table label="Deployments" items={site.deployments} idOf={({ number }) => number} nameOf={({ number }) => `deployment ${number}`} actionsOf={actionsFor}
        empty={site.error ? 'The first deployment starts when the VPS can read the repository.' : 'The first deployment starts in a moment.'}
        columns={[
          { name: 'Deployment', show: ({ number, commit, message }) => <TwoLines main={message || (commit ? `Commit ${commit.slice(0, 7)}` : `Deployment ${number}`)} sub={commit && `${number}, commit ${commit.slice(0, 7)}`} /> },
          { name: 'State', width: 'w-32', show: ({ number, state }) => number === site.live ? <Status tone="success">Live</Status> : <Status tone={STATES[state].tone}>{STATES[state].text}</Status> },
          { name: 'Started', width: 'w-40', show: ({ createdAt }) => dateTime(createdAt) },
          { name: 'Took', width: 'w-40', show: timeOf },
        ]} />
      {logOf !== null && <LogModal name={`deployment ${logOf}`} path={`/sites/${name}/log?deployment=${logOf}`} onClose={() => setLogOf(null)} />}
      {confirmation && <ConfirmModal confirmation={confirmation} onClose={() => setConfirmation(null)} />}
      {modals}
    </>
  )
}
