import { useState } from 'react'
import { LabelledField } from '../ui/LabelledField.tsx'
import { Modal } from '../ui/Modal.tsx'
import { useOpenTab } from './openTab.ts'

/** Such a page opens at an address of vps-connect. The WireGuard apps do not have that. */
const isLocal = () => location.hostname === 'localhost'
export const pathOf = (project: string, port: number) => `/projects/${project}/open/${port}`

/** Lets the owner see an app of a project that has no domain. */
export function OpenPortModal({ project, port: known, onClose }: { project: string; port?: number; onClose: () => void }) {
  const [port, setPort] = useState(known ? String(known) : '')
  const { isOpening, openTab } = useOpenTab()
  if (!isLocal()) return (
    <Modal title={`Open ${project}`} onClose={onClose}>
      <p>An app without a domain opens only on a computer that is connected with <span className="text-text">vps connect</span>. Open the dashboard there at <span className="text-text">http://localhost:8787</span>, and choose this again.</p>
    </Modal>
  )
  return (
    <Modal title={`Open ${project}`} submitLabel="Open" isPending={isOpening} onSubmit={() => openTab(pathOf(project, Number(port)))} onClose={onClose}>
      <p>Only you can open it, on this computer. Nobody else sees it, and it needs no domain.</p>
      <LabelledField label="Port" hint="Where your app listens in the project." placeholder="3000" type="number" required min={1} max={65535} step={1} value={port} onChange={e => setPort(e.target.value)} />
    </Modal>
  )
}
