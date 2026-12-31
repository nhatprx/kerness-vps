import { useState } from 'react'
import { api } from '../lib.ts'
import type { Project } from '../types.ts'
import { Button } from '../ui/Button.tsx'
import { LabelledField } from '../ui/LabelledField.tsx'
import { Modal } from '../ui/Modal.tsx'
import { Notice } from '../ui/Notice.tsx'
import { useToast } from '../ui/toast.tsx'
import { useAction } from '../ui/useAction.ts'
import { DomainLink, HttpsHint } from './DomainParts.tsx'

/** The server gave another name than the usual one, because that is taken or reserved. */
export interface Given { address: string; wanted: string }
export const otherName = ({ address, wanted }: Given) => (wanted && address !== wanted ? `${wanted} is taken or reserved, so the address is ${address}.` : '')

interface Props { project: Project; onChanged: () => Promise<void>; onClose: () => void }

/** Opens ports of a project to everybody, under the main domain of the VPS. */
export function PublishModal({ project: { name, address, isPublic, publicPorts }, onChanged, onClose }: Props) {
  const ports = isPublic ? publicPorts : []
  const [port, setPort] = useState('')
  const [note, setNote] = useState('')
  const { isPending, run } = useAction()
  const toast = useToast()
  const change = async (work: () => Promise<unknown>) => { await run(work); await onChanged() }
  const publish = () => change(async () => {
    const given = await api<Given>(`/projects/${name}/public/${Number(port)}`, 'PUT')
    setNote(otherName(given))
    toast(`${given.address} is set up. It can take a minute before it opens.`)
    setPort('')
  })
  if (!address) return (
    <Modal title={`Publish ${name}`} onClose={onClose} footer={<Button look="primary" onClick={() => { location.hash = 'cloudflare' }}>Open the page Cloudflare</Button>}>
      <p>To let others open it, the VPS needs a main domain. Set one up on the page Cloudflare, and each project gets an address of its own under it.</p>
      <p>To see the app only yourself, you need no domain: choose <em>Open in browser</em> in the menu of the project.</p>
    </Modal>
  )
  return (
    <Modal title={`Publish ${name}`} size="medium" submitLabel="Publish" isPending={isPending} onSubmit={publish} onClose={onClose}>
      {ports.length === 0
        ? <p>{name} is private now. Once you publish it, anyone on the internet can open it at <span className="text-text wrap-anywhere">{address}</span>, with HTTPS.</p>
        : <>
          <p>Anyone on the internet can open these addresses, with HTTPS.</p>
          <ul aria-label="Published ports" className="divide-y divide-line rounded-frame border border-line">
            {ports.map(({ port, address }) => (
              <li key={port} className="flex items-center justify-between gap-3 px-3 py-2">
                <span className="min-w-0"><DomainLink domain={{ name: address }} /><span className="block text-micro text-text-muted">Port {port}</span></span>
                <Button aria-label={`Unpublish port ${port}`} disabled={isPending} onClick={() => { setNote(''); void change(() => api(`/projects/${name}/public/${port}`, 'DELETE')) }}>Unpublish</Button>
              </li>
            ))}
          </ul>
          <HttpsHint />
        </>}
      {note && <Notice tone="info">{note}</Notice>}
      <LabelledField label={ports.length > 0 ? 'Another port' : 'Port'} hint={ports.length > 0 ? 'It gets an address of its own, with the port in the name.' : 'Where your app listens in the project.'} placeholder="3000" type="number" required min={1} max={65535} step={1}
        value={port} onChange={e => setPort(e.target.value)} />
    </Modal>
  )
}
