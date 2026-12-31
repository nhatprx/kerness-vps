import { useState } from 'react'
import { api } from '../lib.ts'
import type { DomainState } from '../types.ts'
import { Button } from '../ui/Button.tsx'
import { ConfirmModal } from '../ui/ConfirmModal.tsx'
import { LabelledField } from '../ui/LabelledField.tsx'
import { Modal } from '../ui/Modal.tsx'
import { useAction } from '../ui/useAction.ts'
import { DevelopersDomains } from './OwnDomains.tsx'
import { CloudflareNotice, DomainField, DomainLink, hostOf, HttpsHint, ProgressNotes, useCloudflare, useSetDomain } from './DomainParts.tsx'

/** What the domains lead to. */
type Target = { project: string; site?: never } | { site: string; project?: never }
interface Props { target: Target; state: DomainState; onChanged: () => Promise<void>; onClose: () => void }

export function DomainsModal({ target: { project, site }, state: { domains, connected }, onChanged, onClose }: Props) {
  const [name, setName] = useState('')
  const [port, setPort] = useState('')
  const cloudflare = useCloudflare()
  const { isPending: isRemoving, run } = useAction()
  const { isPending: isAdding, set, question, answer } = useSetDomain()
  const isPending = isRemoving || isAdding
  const mine = domains.filter(domain => project ? domain.project === project : domain.site === site)
  const path = project ? `/projects/${project}/domains` : `/sites/${site}/domains`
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
  if (question) return <ConfirmModal confirmation={question} onClose={() => { answer(); void onChanged() }} />
  return (
    <Modal title={`Domains of ${project ?? site}`} size="medium" submitLabel={cloudflare.isMissing ? undefined : 'Save'} isPending={isPending} onSubmit={add} onClose={onClose}>
      <p>{cloudflare.isMissing && mine.length === 0
        ? <>With a domain, anyone on the internet can open the {project ? 'web app' : 'site'}. To see it only yourself, you need none: choose <em>{project ? 'Open in browser' : 'Open preview'}</em> in the menu.</>
        : <>Anyone on the internet can open the {project ? 'web app' : 'site'} at the domain, with HTTPS. You do not have to open a port on your home modem.</>}</p>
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
        {project && <LabelledField label="Port" hint="Where your app listens in the project." placeholder="3000" type="number" required min={1} max={65535} step={1} value={port} onChange={e => setPort(e.target.value)} />}
      </div>}
    </Modal>
  )
}
