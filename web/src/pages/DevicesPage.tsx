import { useEffect, useState } from 'react'
import { api, dateTime, usePoll } from '../lib.ts'
import type { Device, DynDNS } from '../types.ts'
import { Button } from '../ui/Button.tsx'
import { ConfirmModal, type Confirmation } from '../ui/ConfirmModal.tsx'
import { KeyFileModal } from '../ui/KeyFileModal.tsx'
import { LabelledField } from '../ui/LabelledField.tsx'
import { Modal } from '../ui/Modal.tsx'
import { Loading } from '../ui/Notice.tsx'
import { Status } from '../ui/Status.tsx'
import { Table, TwoLines } from '../ui/Table.tsx'
import { useToast } from '../ui/toast.tsx'
import { useAction } from '../ui/useAction.ts'

interface NewKey { name: string; file: string }

export function DevicesPage() {
  const { data, error, reload } = usePoll<Device[]>('/devices', 10_000)
  const [isAdding, setIsAdding] = useState(false)
  const [isEditingAddress, setIsEditingAddress] = useState(false)
  const [isFollowing, setIsFollowing] = useState(false)
  const [created, setCreated] = useState<NewKey | null>(null)
  const [confirmation, setConfirmation] = useState<Confirmation | null>(null)
  const toast = useToast()
  const askRemove = ({ name, agent }: Device) => setConfirmation({
    title: `Delete ${name}?`, button: 'Delete', isDanger: true, typeName: name,
    text: agent ? 'The dashboard can no longer change the resources of the VPS, until you create a new key file on the Host page.'
      : 'This device loses its connection right away, and its key file stops working.',
    action: async () => { await api(`/devices/${name}`, 'DELETE'); toast(`Deleted ${name}`); await reload() },
  })
  return (
    <>
      <div className="flex shrink-0 items-center justify-between gap-3">
        <p className="text-mini text-text-secondary">Only the devices below can connect to the dashboard. If you lose a device or stop using it, delete it right away.</p>
        <div className="flex shrink-0 gap-2">
          <Button onClick={() => setIsEditingAddress(true)}>VPS address</Button>
          <Button onClick={() => setIsFollowing(true)}>Auto-update IP</Button>
          <Button look="primary" onClick={() => setIsAdding(true)}>Add device</Button>
        </div>
      </div>
      {(!data || error) && <Loading error={error} />}
      {data && <Table label="Devices" items={data} idOf={({ name }) => name} nameOf={({ name }) => name} empty="No devices yet."
        actionsOf={device => (device.current ? [] : [{ name: 'Delete', onSelect: () => askRemove(device) }])}
        columns={[
          { name: 'Device', show: ({ name, agent, current, ip }) => <TwoLines main={name} sub={agent ? `Windows computer that runs the VPS · ${ip}` : current ? `This device · ${ip}` : ip} /> },
          { name: 'Status', width: 'w-36', show: ({ online, lastSeen }) => <Status tone={online ? 'success' : 'neutral'}>{online ? 'Connected' : lastSeen ? 'Offline' : 'Never connected'}</Status> },
          { name: 'Last connected', width: 'w-44', isNumber: true, show: ({ lastSeen }) => (lastSeen ? dateTime(lastSeen) : '–') },
          { name: 'Added', width: 'w-44', isNumber: true, show: ({ createdAt }) => dateTime(createdAt) },
        ]} />}
      {isEditingAddress && <EditAddress onClose={() => setIsEditingAddress(false)} />}
      {isFollowing && <FollowAddress onClose={() => setIsFollowing(false)} />}
      {isAdding && <AddDevice onClose={() => setIsAdding(false)} onAdded={key => { setCreated(key); void reload() }} />}
      {created && <KeyFileModal title={`Key file of ${created.name}`} file={created.file} fileName={`${created.name}.conf`} onClose={() => setCreated(null)}
        text="This file is the key to your VPS and is shown only once. Download it, copy it to that device, then delete the copy on this computer." />}
      {confirmation && <ConfirmModal confirmation={confirmation} onClose={() => setConfirmation(null)} />}
    </>
  )
}

function AddDevice({ onClose, onAdded }: { onClose: () => void; onAdded: (key: NewKey) => void }) {
  const [name, setName] = useState('')
  const { isPending, run } = useAction()
  const add = () => run(async () => {
    const { file } = await api<{ file: string }>('/devices', 'POST', { name })
    onAdded({ name, file })
    onClose()
  })
  return (
    <Modal title="Add device" submitLabel="Add" isPending={isPending} onSubmit={add} onClose={onClose}>
      <LabelledField label="Device name" hint="Lowercase letters a to z, numbers and hyphens" placeholder="ipad" required maxLength={31} pattern="[a-z0-9][a-z0-9\-]*"
        autoComplete="off" autoCapitalize="none" spellCheck={false} value={name} onChange={e => setName(e.target.value)} />
    </Modal>
  )
}

function EditAddress({ onClose }: { onClose: () => void }) {
  const [endpoint, setEndpoint] = useState('')
  const { isPending, run } = useAction()
  useEffect(() => { void run(async () => setEndpoint((await api<{ endpoint: string }>('/endpoint')).endpoint)) }, [])
  const save = () => run(async () => { await api('/endpoint', 'PUT', { endpoint }); onClose() })
  return (
    <Modal title="VPS address" submitLabel="Save" isPending={isPending} onSubmit={save} onClose={onClose}>
      <LabelledField label="Addresses" hint="IPs or domain names, with commas between them. Devices try them from left to right, and get a new list by themselves the next time they connect. The address in your home network is added for you."
        placeholder="203.0.113.5, vps.example.com" required autoComplete="off" autoCapitalize="none" spellCheck={false} value={endpoint} onChange={e => setEndpoint(e.target.value)} />
    </Modal>
  )
}

function FollowAddress({ onClose }: { onClose: () => void }) {
  const [state, setState] = useState<DynDNS | null>(null)
  const [name, setName] = useState('')
  const [token, setToken] = useState('')
  const { isPending, run } = useAction()
  useEffect(() => { void run(async () => { const now = await api<DynDNS>('/dyndns'); setState(now); setName(now.name) }) }, [])
  const save = () => run(async () => { await api('/dyndns', 'PUT', { name: name.trim(), token: token.trim() }); onClose() }, name.trim() ? 'Auto-update IP is on' : 'Auto-update IP is off')
  return (
    <Modal title="Auto-update IP" submitLabel="Save" isPending={isPending} onSubmit={save} onClose={onClose}>
      <p className="text-mini text-text-secondary">Your internet provider can change the IP of your home. The VPS then writes the new IP to a domain name on Cloudflare, so devices away from home can still find the VPS.</p>
      {state?.name && <p role="status" className="text-mini text-text-secondary">{state.error ?? (state.ip ? `Now points to ${state.ip}` : 'Checking…')}</p>}
      <LabelledField label="Domain name" hint="A name that is not used for anything else. Leave empty to turn this off." placeholder="vps.example.com"
        autoComplete="off" autoCapitalize="none" spellCheck={false} value={name} onChange={e => setName(e.target.value)} />
      <LabelledField label="Cloudflare token" type="password" hint={state?.hasToken ? 'Saved. Leave empty to keep it.' : 'Create it in Cloudflare → My Profile → API Tokens, with the permissions Zone:Read and DNS:Edit for this domain only.'}
        autoComplete="off" value={token} onChange={e => setToken(e.target.value)} />
    </Modal>
  )
}
