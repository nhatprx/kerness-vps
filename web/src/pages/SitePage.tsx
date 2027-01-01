import { useState, type ReactNode } from 'react'
import { goTo } from '../app/routes.ts'
import { api, bytes, dateTime, duration, usePoll } from '../lib.ts'
import type { Deployment, DomainState, Me, Site } from '../types.ts'
import { ActionMenu, type Action } from '../ui/ActionMenu.tsx'
import { Button } from '../ui/Button.tsx'
import { ConfirmModal, type Confirmation } from '../ui/ConfirmModal.tsx'
import { LogModal } from '../ui/LogModal.tsx'
import { Loading, Notice } from '../ui/Notice.tsx'
import { Facts, Panel } from '../ui/Panel.tsx'
import { Status } from '../ui/Status.tsx'
import { Table, TwoLines } from '../ui/Table.tsx'
import { Going, RepositoryLink } from './AppParts.tsx'
import { Names, ProgressNotes } from './DomainParts.tsx'
import { InstanceFrame, NoInstance, PublishHint, Setting, Settings, tabOf, type Tab } from './InstanceFrame.tsx'
import { diskOf, namesOfSite, useHealth } from './InstanceParts.tsx'
import { SiteStats } from './InstanceStats.tsx'
import { DomainsPanel } from './ProjectDomains.tsx'
import { PeopleWithRights } from './Sharing.tsx'
import { siteConfigOf } from './SiteForms.tsx'
import { canPreview, siteStateOf, useSiteActions } from './SiteParts.tsx'
import { VariablesPanel } from './VariablesPanel.tsx'

const STATES = {
  waiting: { tone: 'info', text: 'Waiting' },
  building: { tone: 'info', text: 'Building…' },
  ready: { tone: 'neutral', text: 'Ready' },
  failed: { tone: 'danger', text: 'Failed' },
} as const

const timeOf = ({ startedAt, finishedAt }: Deployment) => startedAt && finishedAt ? duration(Math.max(1, (finishedAt - startedAt) / 1000)) : '–'

/** A static site, at `#sites/NAME`. It has no machine, so also no terminal, databases or limits. */
export function SitePage({ name, tab: wanted, me }: { name: string; tab: string; me: Me }) {
  const { isOwner } = me
  const { data, error, reload } = usePoll<Site[]>('/sites', 3000)
  const { data: web, reload: reloadWeb } = usePoll<DomainState>('/domains', 5000)
  const health = useHealth()?.find(one => one.kind === 'site' && one.name === name)?.health
  const [logOf, setLogOf] = useState<number | null>(null)
  const actions = useSiteActions({ me, sites: data, web, reload, reloadWeb, onDeleted: () => goTo('#instances') })
  if (!data) return <Loading error={error} />
  const site = data.find(one => one.name === name)
  if (!site) return <NoInstance name={name} />

  const { canManage, live, deployments: [last] } = site
  const names = namesOfSite(site, web)
  const tabs: Tab[] = ['overview', 'deployments', ...(canManage ? ['variables'] as const : []), ...(isOwner ? ['domains'] as const : []), 'stats', ...(canManage ? ['settings'] as const : [])]
  const tab = tabOf(wanted, tabs)
  const publishHint = live > 0 && names?.length === 0 && actions.mayPublish(site)
    && <PublishHint what={<>The site is built. Nobody can open it from the internet yet. Publish it at <span className="text-text wrap-anywhere">{site.address}</span> when it is ready.</>} onPublish={() => actions.publish(site)} />
  const saveVariables = async (env: Record<string, string | null>) => { await api(`/sites/${name}`, 'PUT', { ...siteConfigOf(site), env }); await reload() }
  const menu = actions.actionsOf(site, true)
  return (
    <InstanceFrame instance={{ kind: 'site', name }} type="Static site" state={siteStateOf(site)} health={health} tabs={tabs} tab={tab} actions={<>
      {isOwner && canPreview() && live > 0 && <Button onClick={() => actions.preview(site)}>Open preview</Button>}
      {menu.length > 0 && <ActionMenu label={`Actions for ${name}`} actions={menu} />}
    </>}>
      {error && <Notice tone="danger">{error}</Notice>}
      {site.error && <Notice tone="warning">
        Cannot look for new commits: {site.error}{canManage && site.private && site.key && <>. <button type="button" className="underline underline-offset-2" onClick={() => actions.showKey(site)}>Show the deploy key</button></>}
      </Notice>}
      {last?.state === 'failed' && (tab === 'overview' || tab === 'deployments') && <Notice tone="danger">
        Deployment {last.number} failed{last.error && `: ${last.error}`}.{live ? ' Visitors still see the one before it.' : ''}{' '}
        {canManage && <button type="button" className="underline underline-offset-2" onClick={() => setLogOf(last.number)}>Open its log</button>}
      </Notice>}
      {(tab === 'overview' || tab === 'deployments') && publishHint}
      {tab === 'overview' && <>
        <Panel title="Overview" className="shrink-0">
          <Facts facts={[
            ['Address', !names ? '–' : names.length > 0 ? <Names key="names" names={names} />
              : !live ? 'None yet' : !isOwner ? 'Private. Publish the site to open it.' : `Private. ${canPreview() ? 'Only you can see the site, with Open preview.' : 'Only you can see the site, on a computer with VPS Connect.'}`],
            ['Last deployment', last ? dateTime(last.createdAt) : 'None yet'],
            ['Disk', `${bytes(diskOf(site), 0)} for the versions that are kept`],
            ...(isOwner ? [['Person', site.owner === 'owner' ? 'You' : site.owner] satisfies [string, ReactNode]] : []),
            ...(canManage ? [['Repository', <RepositoryLink key="repository" repository={site.repository} branch={site.branch} />], ...buildFacts(site)] satisfies [string, ReactNode][] : []),
          ]} />
        </Panel>
        {names && <ProgressNotes names={names} />}
      </>}
      {tab === 'deployments' && <Deployments site={site} onLog={setLogOf} reload={reload} />}
      {tab === 'variables' && <VariablesPanel stored={site.env} placeholder="VITE_API_URL" onSave={saveVariables}
        hint="They are for the build, and the site is built again after a change. The build puts some of them into the website, for example those that start with VITE_. Everybody can read those, so never use them for a password." />}
      {tab === 'domains' && web && <DomainsPanel target={{ site: name }} state={web} onChanged={reloadWeb} />}
      {tab === 'stats' && <SiteStats site={name} isOwner={isOwner} />}
      {tab === 'settings' && <Settings>
        <Setting title="Code and build" action={<>
          {site.private && site.key && <Button onClick={() => actions.showKey(site)}>Deploy key</Button>}
          <Button onClick={() => actions.change(site)}>Change the site</Button>
        </>}>{site.repository}, branch {site.branch}. {site.command ? <>Built with <code>{site.command}</code>, from the folder {site.output}.</> : 'The files are published as they are.'}</Setting>
        {actions.isOwn(site) && <Setting title="Delete" action={<Button look="danger" onClick={() => actions.remove(site)}>Delete instance</Button>}>The site goes offline, and its deployments are deleted. The repository stays as it is.</Setting>}
      </Settings>}
      {tab === 'settings' && isOwner && <PeopleWithRights kind="site" name={name} owner={site.owner} />}
      {logOf !== null && <LogModal name={`deployment ${logOf}`} path={`/sites/${name}/log?deployment=${logOf}`} isLive={last?.number === logOf && last.state === 'building'} onClose={() => setLogOf(null)} />}
      {actions.modals}
    </InstanceFrame>
  )
}

const buildFacts = ({ command, output }: Site): [string, ReactNode][] => [
  ['Build command', command || 'None. The files are published as they are.'],
  ['Output folder', output === '.' ? 'The whole repository' : output],
]

function Deployments({ site: { name, live, deployments, canManage, error }, onLog, reload }: { site: Site; onLog: (number: number) => void; reload: () => Promise<void> }) {
  const [confirmation, setConfirmation] = useState<Confirmation | null>(null)
  const going = deployments.find(({ state }) => state === 'building') ?? deployments.find(({ state }) => state === 'waiting')
  const actionsFor = ({ number, state, kept }: Deployment): Action[] => !canManage ? [] : [
    ...(state === 'waiting' ? [] : [{ name: 'Log', onSelect: () => onLog(number) }]),
    ...(kept && number !== live ? [{ name: 'Make live', onSelect: () => setConfirmation({
      title: `Go to deployment ${number}?`, button: 'Make live', text: 'Visitors see this deployment at once. The next push to GitHub replaces it.',
      action: async () => { await api(`/sites/${name}/live`, 'POST', { deployment: number }); await reload() },
    }) }] : []),
  ]
  return (
    <>
      {going && canManage && <Going key={going.number} number={going.number} state={going.state as 'waiting'} path={`/sites/${name}/log?deployment=${going.number}`} />}
      <Table label="Deployments" items={deployments} idOf={({ number }) => number} nameOf={({ number }) => `deployment ${number}`} actionsOf={actionsFor}
        empty={error ? 'The first deployment starts when the VPS can read the repository.' : 'The first deployment starts in a moment.'}
        columns={[
          { name: 'Deployment', show: ({ number, commit, message }) => <TwoLines main={message || (commit ? `Commit ${commit.slice(0, 7)}` : `Deployment ${number}`)} sub={commit && `${number}, commit ${commit.slice(0, 7)}`} /> },
          { name: 'State', width: 'w-32', show: ({ number, state }) => number === live ? <Status tone="success">Live</Status> : <Status tone={STATES[state].tone}>{STATES[state].text}</Status> },
          { name: 'Started', width: 'w-40', show: ({ createdAt }) => dateTime(createdAt) },
          { name: 'Took', width: 'w-40', show: timeOf },
        ]} />
      {confirmation && <ConfirmModal confirmation={confirmation} onClose={() => setConfirmation(null)} />}
    </>
  )
}
