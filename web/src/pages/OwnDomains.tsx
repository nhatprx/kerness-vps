import { useState } from 'react'
import { goToCloudflare } from '../app/routes.ts'
import { api, usePoll } from '../lib.ts'
import type { MyCloudflare, OwnDomain } from '../types.ts'
import { Button } from '../ui/Button.tsx'
import { LabelledField, LabelledSelect } from '../ui/LabelledField.tsx'
import { Modal } from '../ui/Modal.tsx'
import { Loading, Notice } from '../ui/Notice.tsx'
import { Status, type Tone } from '../ui/Status.tsx'
import { useAction } from '../ui/useAction.ts'
import { DomainLink, HttpsHint, ProgressNotes } from './DomainParts.tsx'

// Names in the Cloudflare account of a developer. The owner of the VPS has other ones, see ProjectDomains.tsx.

const STATES: Record<OwnDomain['state'], { tone: Tone; text: string }> = {
  connected: { tone: 'success', text: 'Connected' },
  connecting: { tone: 'info', text: 'Connecting…' },
  off: { tone: 'neutral', text: 'Project is off' },
  unknown: { tone: 'warning', text: 'Not checked' },
  failed: { tone: 'warning', text: 'Not working' },
}
export const OwnState = ({ state }: Pick<OwnDomain, 'state'>) => <Status tone={STATES[state].tone}>{STATES[state].text}</Status>

const path = (project: string, name: string) => `/projects/${project}/own-domains/${encodeURIComponent(name)}`

/** The names that a developer gives to their own project. It is no form of its own, so it can stand in one. */
export function OwnDomains({ project }: { project: string }) {
  const { data, error, reload } = usePoll<MyCloudflare>('/my/cloudflare', 5000)
  const [chosen, setChosen] = useState('')
  const [first, setFirst] = useState('')
  const [port, setPort] = useState('')
  const { isPending, run } = useAction()
  if (!data) return <Loading error={error} />
  const zones = data.zones.filter(({ status }) => status === 'active').map(({ name }) => name)
  const zone = zones.includes(chosen) ? chosen : zones[0] ?? ''
  const label = first.trim().toLowerCase()
  const name = label ? `${label}.${zone}` : zone
  const mine = data.domains.filter(domain => domain.project === project)
  // Also after an error: a part may be done.
  const change = async (work: () => Promise<unknown>, success: string) => { const isDone = await run(work, success); await reload(); return isDone }
  const isReady = zone !== '' && Number(port) >= 1 && Number(port) <= 65535
  const add = async () => {
    if (!isReady || isPending) return
    if (await change(() => api(path(project, name), 'PUT', { port: Number(port) }), `${name} is set up. Its link appears when it works.`)) { setFirst(''); setPort('') }
  }
  return (
    <section aria-label="Your own domains" className="flex flex-col gap-4" onKeyDown={e => { if (e.key === 'Enter' && e.target instanceof HTMLInputElement) { e.preventDefault(); void add() } }}>
      <p>With a domain in your own Cloudflare account, anyone on the internet can open the web app at a name that you choose, with HTTPS.</p>
      {mine.length > 0 && <ul aria-label="Names of this project" className="divide-y divide-line rounded-frame border border-line">
        {mine.map(domain => (
          <li key={domain.name} className="flex items-center justify-between gap-3 px-3 py-2">
            <span className="min-w-0">
              <DomainLink domain={domain} />
              <span className="block text-micro text-text-muted">Port {domain.port} · {STATES[domain.state].text}</span>
              {domain.error && <span className="block text-micro text-warning wrap-anywhere">{domain.error}</span>}
            </span>
            <Button aria-label={`Remove ${domain.name}`} disabled={isPending} onClick={() => void change(() => api(path(project, domain.name), 'DELETE'), `${domain.name} is removed`)}>Remove</Button>
          </li>
        ))}
      </ul>}
      {/* While the project is off or a name is refused, that is what counts, and is said above. */}
      <ProgressNotes names={mine.filter(({ state }) => state !== 'off' && state !== 'failed')} />
      {mine.length > 0 && <HttpsHint />}
      {data.error && <Notice tone="warning">{data.error}. <button type="button" className="underline underline-offset-2" onClick={goToCloudflare}>Open the page Cloudflare</button></Notice>}
      {!data.isConnected
        ? <div className="flex flex-wrap items-center justify-between gap-3 rounded-frame border border-line px-4 py-3">
          <p className="min-w-0 flex-1 basis-48">Connect your Cloudflare account first. You only do this once.</p>
          <Button look="primary" onClick={goToCloudflare}>Connect Cloudflare</Button>
        </div>
        : zones.length === 0
          ? <Notice tone="info">There is no active domain that your token can use. Add one at Cloudflare, or connect again with a token for it.</Notice>
          : <>
            <div className="grid grid-cols-[minmax(0,1fr)_minmax(0,1fr)_6rem] gap-4 max-sm:grid-cols-1">
              <LabelledField label="Name" hint="Empty for the domain itself." placeholder="shop" autoComplete="off" autoCapitalize="none" spellCheck={false} value={first} onChange={e => setFirst(e.target.value)} />
              <LabelledSelect label="Domain" value={zone} onChange={setChosen} options={zones.map(name => ({ value: name, name }))} />
              <LabelledField label="Port" placeholder="3000" type="number" min={1} max={65535} step={1} value={port} onChange={e => setPort(e.target.value)} />
            </div>
            <div className="flex flex-wrap items-center justify-between gap-3">
              <p className="min-w-0 flex-1 basis-48 text-micro text-text-muted">The port is where your app listens in the project. A name that is in use at Cloudflare is never changed.</p>
              <Button look="primary" disabled={isPending || !isReady} onClick={add}>Add {name}</Button>
            </div>
          </>}
    </section>
  )
}

export const OwnDomainsModal = ({ project, onClose }: { project: string; onClose: () => void }) => (
  <Modal title={`Domains of ${project}`} size="medium" onClose={onClose}><OwnDomains project={project} /></Modal>
)

/** What the owner of the VPS sees of the names that a developer has given to a project. Nothing without any. */
export function DevelopersDomains({ project }: { project: string }) {
  const { data, reload } = usePoll<OwnDomain[]>('/own-domains', 5000)
  const { isPending, run } = useAction()
  const names = data?.filter(domain => domain.project === project) ?? []
  if (names.length === 0) return null
  return (
    <section aria-label="Domains of the developer" className="flex flex-col gap-2">
      <p>These names are in the Cloudflare account of the developer of this project. Only they can add some.</p>
      <ul className="divide-y divide-line rounded-frame border border-line">
        {names.map(domain => {
          const { name, port, state } = domain
          return <li key={name} className="flex items-center justify-between gap-3 px-3 py-2">
            <span className="min-w-0"><DomainLink domain={domain} /><span className="block text-micro text-text-muted">Port {port} · {STATES[state].text}</span></span>
            <Button aria-label={`Remove ${name}`} disabled={isPending} onClick={() => run(() => api(path(project, name), 'DELETE'), `${name} is removed`).then(reload)}>Remove</Button>
          </li>
        })}
      </ul>
    </section>
  )
}
