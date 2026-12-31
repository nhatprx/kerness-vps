import { useState } from 'react'
import { api } from '../lib.ts'
import type { Project } from '../types.ts'
import { Button } from '../ui/Button.tsx'
import { LabelledField } from '../ui/LabelledField.tsx'
import { Modal } from '../ui/Modal.tsx'
import { useToast } from '../ui/toast.tsx'
import { useAction } from '../ui/useAction.ts'
import { DomainLink, HttpsHint, ProgressNotes } from './DomainParts.tsx'

/** `port` is where its app answers, if that is known. */
interface Props { project: Project; port?: number | undefined; onChanged: () => Promise<void>; onClose: () => void }

/** Opens ports of a project to everybody, under the main domain of the VPS. */
export function PublishModal({ project: { name, address, isPublic, publicPorts }, port: known, onChanged, onClose }: Props) {
  const ports = isPublic ? publicPorts : []
  const [port, setPort] = useState(() => (known && !ports.some(one => one.port === known) ? String(known) : ''))
  const { isPending, run } = useAction()
  const toast = useToast()
  const change = async (work: () => Promise<unknown>) => { await run(work); await onChanged() }
  const publish = () => change(async () => {
    const { address } = await api<{ address: string }>(`/projects/${name}/public/${Number(port)}`, 'PUT')
    toast(`Creating ${address}`)
    setPort('')
  })
  if (!address) return (
    <Modal title={`Publish ${name}`} onClose={onClose} footer={<Button look="primary" onClick={() => { location.hash = 'cloudflare' }}>Open the page Cloudflare</Button>}>
      <p>To let others open it, the VPS needs a main domain. Set one up on the page Cloudflare, and each instance gets an address of its own under it.</p>
      <p>To see the app only yourself, you need no domain: choose <em>Open in browser</em> in the menu of the instance.</p>
    </Modal>
  )
  return (
    <Modal title={`Publish ${name}`} size="medium" submitLabel="Publish" isPending={isPending} onSubmit={publish} onClose={onClose}>
      {ports.length === 0
        ? <p>{name} is private now. Once you publish it, anyone on the internet can open it at <span className="text-text wrap-anywhere">{address}</span>, with HTTPS.</p>
        : <>
          <p>Anyone on the internet can open these addresses, with HTTPS.</p>
          <ul aria-label="Published ports" className="divide-y divide-line rounded-frame border border-line">
            {ports.map(({ port, address, progress }) => (
              <li key={port} className="flex items-center justify-between gap-3 px-3 py-2">
                <span className="min-w-0"><DomainLink domain={{ name: address, progress }} /><span className="block text-micro text-text-muted">Port {port}</span></span>
                <Button aria-label={`Unpublish port ${port}`} disabled={isPending} onClick={() => change(() => api(`/projects/${name}/public/${port}`, 'DELETE'))}>Unpublish</Button>
              </li>
            ))}
          </ul>
          <ProgressNotes names={ports.map(({ address, progress }) => ({ name: address, progress }))} />
          <HttpsHint />
        </>}
      <LabelledField label={ports.length > 0 ? 'Another port' : 'Port'} hint={ports.length > 0 ? 'It gets an address of its own, with the port in the name.' : 'Where your app listens.'} placeholder="3000" type="number" required min={1} max={65535} step={1}
        value={port} onChange={e => setPort(e.target.value)} />
    </Modal>
  )
}
