import { useState } from 'react'
import { api, dateTime, usePoll } from '../lib.ts'
import type { DomainState, Site } from '../types.ts'
import type { Action } from '../ui/ActionMenu.tsx'
import { Button } from '../ui/Button.tsx'
import { Loading, Notice } from '../ui/Notice.tsx'
import { Table, TwoLines } from '../ui/Table.tsx'
import { useAction } from '../ui/useAction.ts'
import { DomainLink } from './ProjectDomains.tsx'
import { DeployKeyModal, SiteModal } from './SiteForms.tsx'
import { SiteState, useSiteActions } from './SiteParts.tsx'

export function SitesPage() {
  const { data, error, reload } = usePoll<Site[]>('/sites', 5000)
  const { data: web, error: webError, reload: reloadWeb } = usePoll<DomainState>('/domains', 5000)
  const { run } = useAction()
  const [isCreating, setIsCreating] = useState(false)
  const [created, setCreated] = useState<string | null>(null)
  const { actionsOf, modals } = useSiteActions({ web, reload, reloadWeb })
  if (!data) return <Loading error={error} />
  const lost = web?.domains.filter(({ site }) => site && !data.some(({ name }) => name === site)) ?? []
  const add = <Button look="primary" onClick={() => setIsCreating(true)}>Add site</Button>
  const newSite = data.find(({ name }) => name === created)
  return (
    <>
      <div className="flex shrink-0 items-center justify-between gap-3">
        <p className="max-w-180 text-mini text-text-secondary">Static websites from GitHub. The VPS looks for new commits every minute, builds them and puts them online by itself.</p>
        {data.length > 0 && add}
      </div>
      {error && <Notice tone="danger">{error}</Notice>}
      {(web?.error ?? webError) && <Notice tone="warning">Domains: {web?.error ?? webError}</Notice>}
      {lost.map(({ name, site }) => (
        <Notice key={name} tone="warning">
          {name} leads to the site {site}, which does not exist any more.{' '}
          <button type="button" className="underline underline-offset-2" onClick={() => run(() => api(`/sites/${site}/domains/${name}`, 'DELETE')).then(reloadWeb)}>Remove this domain</button>
        </Notice>
      ))}
      <Table label="Sites" items={data} idOf={({ name }) => name} nameOf={({ name }) => name}
        actionsOf={(site): Action[] => [{ name: 'Deployments', onSelect: () => { location.hash = `sites/${site.name}` } }, ...actionsOf(site)]}
        empty={<div className="flex flex-col items-center gap-3">
          <p className="text-small text-text">No sites yet</p>
          <p className="max-w-110">Choose a repository with a website that needs no server of its own, such as one made with Vite or Astro, or plain HTML.</p>
          {add}
        </div>}
        columns={[
          { name: 'Site', show: ({ name, repository, branch }) => (
            <TwoLines main={<a href={`#sites/${name}`} className="hover:underline underline-offset-2">{name}</a>} sub={`${repository}, ${branch}`} />
          ) },
          { name: 'State', width: 'w-44', show: site => <SiteState site={site} /> },
          { name: 'Domains', width: 'w-60', show: ({ name }) => {
            const mine = web?.domains.filter(({ site }) => site === name) ?? []
            return mine.length > 0 ? <div className="flex min-w-0 flex-col">{mine.map(domain => <DomainLink key={domain.name} domain={domain} />)}</div> : '–'
          } },
          { name: 'Last deployment', width: 'w-40', show: ({ deployments: [last] }) => last ? dateTime(last.createdAt) : '–' },
        ]} />
      {isCreating && <SiteModal onClose={() => setIsCreating(false)} onSaved={async name => { await reload(); setIsCreating(false); setCreated(name) }} />}
      {newSite?.private && <DeployKeyModal site={newSite} onReload={reload} onClose={() => setCreated(null)} />}
      {modals}
    </>
  )
}
