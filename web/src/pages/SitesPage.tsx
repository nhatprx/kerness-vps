import { useState } from 'react'
import { api, dateTime, usePoll } from '../lib.ts'
import type { DomainState, Me, Site } from '../types.ts'
import type { Action } from '../ui/ActionMenu.tsx'
import { Button } from '../ui/Button.tsx'
import { Loading, Notice } from '../ui/Notice.tsx'
import { Table, TwoLines } from '../ui/Table.tsx'
import { useAction } from '../ui/useAction.ts'
import { Names } from './DomainParts.tsx'
import { SiteModal } from './SiteForms.tsx'
import { SiteState, useSiteActions } from './SiteParts.tsx'

/** The server only sends the sites that `me` may see, and refuses all that is not offered here. */
export function SitesPage({ me }: { me: Me }) {
  const { isOwner, limits, used } = me
  const { data, error, reload } = usePoll<Site[]>('/sites', 5000)
  const { data: web, error: webError, reload: reloadWeb } = usePoll<DomainState>('/domains', 5000)
  const { run } = useAction()
  const [isCreating, setIsCreating] = useState(false)
  const { actionsOf, onSaved, modals } = useSiteActions({ me, sites: data, web, reload, reloadWeb })
  if (!data) return <Loading error={error} />
  const lost = web?.domains.filter(({ site }) => site && !data.some(({ name }) => name === site)) ?? []
  /** For somebody who may have sites of their own. */
  const isMaker = isOwner || (limits?.projects ?? 0) > 0
  const hasRoom = isOwner || !limits || !used || (used.projects < limits.projects && used.diskGB < limits.diskGB)
  const isShared = isOwner && data.some(({ owner }) => owner !== 'owner')
  const add = isMaker && <Button look="primary" disabled={!hasRoom} onClick={() => setIsCreating(true)}>Add site</Button>
  return (
    <>
      <div className="flex shrink-0 items-center justify-between gap-3">
        <p className="max-w-180 text-mini text-text-secondary">Static websites from GitHub. The VPS looks for new commits every minute, and builds them by itself. A new site is private until {isOwner ? 'you publish it or give it a domain' : 'it is published. Until then, only the owner of the VPS can open it'}.</p>
        {data.length > 0 && add}
      </div>
      {error && <Notice tone="danger">{error}</Notice>}
      {(web?.error ?? webError) && <Notice tone="warning">Domains: {web?.error ?? webError}</Notice>}
      {isMaker && !hasRoom && <Notice tone="info">You have used what you were given, so there is no room for another site. Delete a project or a site, make a project smaller, or ask the owner of the VPS for more.</Notice>}
      {isOwner && lost.map(({ name, site }) => (
        <Notice key={name} tone="warning">
          {name} leads to the site {site}, which does not exist any more.{' '}
          <button type="button" className="underline underline-offset-2" onClick={() => run(() => api(`/sites/${site}/domains/${name}`, 'DELETE')).then(reloadWeb)}>Remove this domain</button>
        </Notice>
      ))}
      <Table label="Sites" items={data} idOf={({ name }) => name} nameOf={({ name }) => name}
        actionsOf={(site): Action[] => [{ name: 'Deployments', onSelect: () => { location.hash = `sites/${site.name}` } }, ...actionsOf(site)]}
        empty={!isMaker ? 'No site is shared with you yet. Ask the owner of the VPS.' : <div className="flex flex-col items-center gap-3">
          <p className="text-small text-text">No sites yet</p>
          <p className="max-w-110">Choose a repository with a website that needs no server of its own, such as one made with Vite or Astro, or plain HTML.</p>
          {add}
        </div>}
        columns={[
          { name: 'Site', show: ({ name, repository, branch }) => (
            <TwoLines main={<a href={`#sites/${name}`} className="hover:underline underline-offset-2">{name}</a>} sub={repository && `${repository}, ${branch}`} />
          ) },
          ...(isShared ? [{ name: 'Person', width: 'w-24', show: ({ owner }: Site) => (owner === 'owner' ? 'You' : owner) }] : []),
          { name: 'State', width: 'w-44', show: site => <SiteState site={site} /> },
          { name: 'Address', width: 'w-60', show: ({ name, address, isPublic, progress }) => web
            ? <Names names={[...web.domains.filter(({ site }) => site === name), ...(isPublic ? [{ name: address, progress }] : [])]} /> : '–' },
          { name: 'Last deployment', width: 'w-40', show: ({ deployments: [last] }) => last ? dateTime(last.createdAt) : '–' },
        ]} />
      {isCreating && <SiteModal onClose={() => setIsCreating(false)} onSaved={name => onSaved(name)} />}
      {modals}
    </>
  )
}
