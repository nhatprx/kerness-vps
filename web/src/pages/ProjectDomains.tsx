import { useState } from 'react'
import { api } from '../lib.ts'
import type { DomainState } from '../types.ts'
import { Button } from '../ui/Button.tsx'
import { ConfirmModal } from '../ui/ConfirmModal.tsx'
import { LabelledField } from '../ui/LabelledField.tsx'
import { Panel } from '../ui/Panel.tsx'
import { useAction } from '../ui/useAction.ts'
import { DevelopersDomains } from './OwnDomains.tsx'
import { CloudflareNotice, DomainField, DomainLink, hostOf, HttpsHint, ProgressNotes, useCloudflare, useSetDomain } from './DomainParts.tsx'

/** What the domains lead to. */
type Target = { project: string; site?: never; fn?: never } | { site: string; project?: never; fn?: never } | { fn: string; project?: never; site?: never }
interface Props { target: Target; state: DomainState; onChanged: () => Promise<void> }

/** The names that the owner of the VPS gives to an instance. */
export function DomainsPanel({ target: { project, site, fn }, state: { domains, connected }, onChanged }: Props) {
  const [name, setName] = useState('')
  const [port, setPort] = useState('')
  const cloudflare = useCloudflare()
  const { isPending: isRemoving, run } = useAction()
  const { isPending: isAdding, set, question, answer } = useSetDomain()
  const isPending = isRemoving || isAdding
  const mine = domains.filter(domain => (project ? domain.project === project : site ? domain.site === site : domain.function === fn))
  const path = `/${project ? `projects/${project}` : site ? `sites/${site}` : `functions/${fn}`}/domains`
  const what = project ? 'web app' : site ? 'site' : 'function'
  const add = async () => {
    const domain = hostOf(name)
    const body = project ? { port: Number(port) } : {}
    await set({ name: domain, path: `${path}/${encodeURIComponent(domain)}`, body, success: `Creating ${domain}`, then: () => { setName(''); setPort('') } })
    // Also after an error: a part may be done.
    await onChanged()
  }
  const remove = async (domain: string) => {
    await run(() => api(`${path}/${domain}`, 'DELETE'), `${domain} is removed`)
    await onChanged()
  }
  return (
    <Panel title={`Domains of ${project ?? site ?? fn}`} className="shrink-0">
      <form className="flex max-w-180 flex-col gap-4 text-mini text-text-secondary" onSubmit={e => { e.preventDefault(); void add() }}>
      <p>{cloudflare.isMissing && mine.length === 0
        ? <>With a domain, anyone on the internet can {fn ? 'call' : 'open'} the {what}. To {fn ? 'call' : 'see'} it only yourself, you need none: {fn ? <>use <em>Try it</em> in its overview</> : <>choose <em>{project ? 'Open in browser' : 'Open preview'}</em> in the menu of the instance</>}.</>
        : <>Anyone on the internet can {fn ? 'call' : 'open'} the {what} at the domain, with HTTPS. You do not have to open a port on your home modem.</>}</p>
      {mine.length > 0 && <ul className="divide-y divide-line rounded-frame border border-line">
        {mine.map(domain => (
          <li key={domain.name} className="flex items-center justify-between gap-3 px-3 py-2">
            <span className="min-w-0"><DomainLink domain={domain} /><span className="block text-micro text-text-muted">{[project && `Port ${domain.port}`, domain.automatic && 'By Publish', connected ? 'Connected' : 'Connecting…'].filter(Boolean).join(' · ')}</span></span>
            {!domain.automatic && <Button disabled={isPending} onClick={() => remove(domain.name)}>Remove</Button>}
          </li>
        ))}
      </ul>}
      <ProgressNotes names={mine} />
      {project && mine.length > 0 && <HttpsHint />}
      {project && <DevelopersDomains project={project} />}
      <CloudflareNotice cloudflare={cloudflare} />
      {!cloudflare.isMissing && <div className={project ? 'grid grid-cols-[minmax(0,1fr)_8rem] gap-4' : ''}>
        <DomainField label="Domain" hint="A name you do not use yet. Its main domain must be at Cloudflare." placeholder="shop.example.com" required zones={cloudflare.zones} value={name} onChange={setName} />
        {project && <LabelledField label="Port" hint="Where your app listens." placeholder="3000" type="number" required min={1} max={65535} step={1} value={port} onChange={e => setPort(e.target.value)} />}
      </div>}
      {!cloudflare.isMissing && <div><Button type="submit" look="primary" disabled={isPending}>Add domain</Button></div>}
      </form>
      {question && <ConfirmModal confirmation={question} onClose={() => { answer(); void onChanged() }} />}
    </Panel>
  )
}
