import { useState } from 'react'
import { api } from '../lib.ts'
import type { Domain, DomainState } from '../types.ts'
import { Button } from '../ui/Button.tsx'
import { LabelledField } from '../ui/LabelledField.tsx'
import { Modal } from '../ui/Modal.tsx'
import { useAction } from '../ui/useAction.ts'

/** What the domains lead to. */
type Target = { project: string; site?: never } | { site: string; project?: never }
interface Props { isOwner: boolean; target: Target; state: DomainState; onChanged: () => Promise<void>; onClose: () => void }

export function DomainsModal({ isOwner, target: { project, site }, state: { domains, hasToken, connected }, onChanged, onClose }: Props) {
  const [name, setName] = useState('')
  const [port, setPort] = useState('')
  const [token, setToken] = useState('')
  const { isPending, run } = useAction()
  const mine = domains.filter(domain => project ? domain.project === project : domain.site === site)
  const path = project ? `/projects/${project}/domains` : `/sites/${site}/domains`
  const change = async (work: () => Promise<unknown>, success: string) => {
    const isDone = await run(work, success)
    await onChanged()
    return isDone
  }
  const add = async () => {
    const domain = hostOf(name)
    const isDone = await change(() => api(`${path}/${encodeURIComponent(domain)}`, 'PUT', { ...(project && { port: Number(port) }), token: token.trim() }), `${domain} is set up. It can take a minute before it opens.`)
    if (isDone) { setName(''); setPort(''); setToken('') }
  }
  const remove = (domain: string) => change(() => api(`${path}/${domain}`, 'DELETE'), `${domain} is removed`)
  const disconnect = () => change(() => api('/domains', 'DELETE'), 'Cloudflare is disconnected')
  return (
    <Modal title={`Domains of ${project ?? site}`} size="medium" submitLabel="Save" isPending={isPending} onSubmit={add} onClose={onClose}>
      <p>Anyone on the internet can open the {project ? 'web app' : 'site'} at the domain, with HTTPS. You do not have to open a port on your home modem.</p>
      {mine.length > 0 && <ul className="divide-y divide-line rounded-frame border border-line">
        {mine.map(domain => (
          <li key={domain.name} className="flex items-center justify-between gap-3 px-3 py-2">
            <span className="min-w-0"><DomainLink domain={domain} /><span className="block text-micro text-text-muted">{[project && `Port ${domain.port}`, connected ? 'Connected' : 'Connecting…'].filter(Boolean).join(' · ')}</span></span>
            <Button disabled={isPending} onClick={() => remove(domain.name)}>Remove</Button>
          </li>
        ))}
      </ul>}
      <div className={project ? 'grid grid-cols-[minmax(0,1fr)_8rem] gap-4' : ''}>
        <LabelledField label="Domain" hint="A name you do not use yet. Its main domain must be at Cloudflare." placeholder="shop.example.com" required
          autoComplete="off" autoCapitalize="none" spellCheck={false} value={name} onChange={e => setName(e.target.value)} />
        {project && <LabelledField label="Port" hint="Where your app listens in the project." placeholder="3000" type="number" required min={1} max={65535} step={1} value={port} onChange={e => setPort(e.target.value)} />}
      </div>
      {!isOwner && !hasToken && <p>The owner of the VPS has to connect Cloudflare first.</p>}
      {isOwner && <TokenField hasToken={hasToken} value={token} onChange={setToken} />}
      {isOwner && hasToken && domains.length === 0 && <div>
        <Button disabled={isPending} onClick={disconnect}>Disconnect Cloudflare</Button>
        <p className="mt-1.5 text-micro text-text-muted">Deletes the saved token here and the tunnel at Cloudflare.</p>
      </div>}
    </Modal>
  )
}

export const TokenField = ({ hasToken, value, onChange }: { hasToken: boolean; value: string; onChange: (value: string) => void }) => (
  <LabelledField label="Cloudflare token" type="password" autoComplete="off" required={!hasToken} value={value} onChange={e => onChange(e.target.value)}
    hint={hasToken ? 'Saved. Leave empty to keep it.' : <>
      Create it at Cloudflare: My Profile, API Tokens, Create Token, Create Custom Token. Give it these three permissions:
      <br />Account, Cloudflare Tunnel, Edit<br />Zone, Zone, Read<br />Zone, DNS, Edit
    </>} />
)

/** People often paste the whole address. */
export const hostOf = (typed: string) => typed.trim().toLowerCase().replace(/^https?:\/\//, '').replace(/\/.*$/, '')

export const DomainLink = ({ domain: { name } }: { domain: Domain }) => (
  <a href={`https://${name}`} target="_blank" rel="noreferrer" className="block truncate text-text underline decoration-line-strong underline-offset-2 hover:decoration-current">{name}</a>
)
