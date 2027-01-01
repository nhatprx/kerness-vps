import { useEffect, useState } from 'react'
import { api, dateTime, usePoll } from '../lib.ts'
import type { Device, DynDNS, Person } from '../types.ts'
import { Button } from '../ui/Button.tsx'
import { ConfirmModal, type Confirmation } from '../ui/ConfirmModal.tsx'
import { KeyFileModal } from '../ui/KeyFileModal.tsx'
import { LabelledField, LabelledSelect } from '../ui/LabelledField.tsx'
import { Modal } from '../ui/Modal.tsx'
import { Loading } from '../ui/Notice.tsx'
import { Status } from '../ui/Status.tsx'
import { Table, TwoLines } from '../ui/Table.tsx'
import { useToast } from '../ui/toast.tsx'
import { useAction, useWhileShown } from '../ui/useAction.ts'
import { ApprovedBrowsers, useBrowsers, WaitingBrowsers } from './Browsers.tsx'
import { CloudflareNotice, DomainField, hostOf, useCloudflare, useSetDomain } from './DomainParts.tsx'

/** The agent has a name inside the VPS that says nothing to people. */
const nameOf = ({ name, agent }: Device) => (agent ? 'Host computer' : name)

export interface NewKey { name: string; file: string }

export function DevicesPage() {
  const { data, error, reload } = usePoll<Device[]>('/devices', 10_000)
  const [isAdding, setIsAdding] = useState(false)
  const [isEditingAddress, setIsEditingAddress] = useState(false)
  const [isFollowing, setIsFollowing] = useState(false)
  const [created, setCreated] = useState<NewKey | null>(null)
  const [confirmation, setConfirmation] = useState<Confirmation | null>(null)
  const browsers = useBrowsers()
  const toast = useToast()
  const askRemove = (device: Device) => setConfirmation({
    title: `Delete ${nameOf(device)}?`, button: 'Delete', isDanger: true, typeName: nameOf(device),
    text: device.agent ? 'The dashboard can no longer change the resources of the VPS, until you create a new key file in Settings, under VPS resources.'
      : 'This device loses its connection right away, and its key file stops working.',
    action: async () => { await api(`/devices/${device.name}`, 'DELETE'); toast(`Deleted ${nameOf(device)}`); await reload() },
  })
  return (
    <>
      <WaitingBrowsers browsers={browsers} />
      <div className="flex shrink-0 flex-wrap items-center justify-between gap-3">
        <p className="text-mini text-text-secondary">The dashboard opens only on the devices below{browsers.isShown ? ', and in the browsers under them' : ''}. If you lose one or stop using it, delete it right away.</p>
        <div className="flex flex-wrap gap-2">
          <Button onClick={() => setIsEditingAddress(true)}>VPS address</Button>
          <Button onClick={() => setIsFollowing(true)}>Auto-update IP</Button>
          <Button look="primary" onClick={() => setIsAdding(true)}>Add device</Button>
        </div>
      </div>
      {(!data || error) && <Loading error={error} />}
      {data && <Table label="Devices" items={data} idOf={({ name }) => name} nameOf={nameOf} empty="No devices yet."
        actionsOf={device => (device.current ? [] : [{ name: 'Delete', onSelect: () => askRemove(device) }])}
        columns={[
          { name: 'Device', show: device => <TwoLines main={nameOf(device)} sub={device.agent ? `Runs the VPS · ${device.ip}` : device.current ? `This device · ${device.ip}` : device.ip} /> },
          { name: 'Person', width: 'w-32', show: ({ person, agent }) => person || (agent ? '–' : 'Removed') },
          { name: 'Status', width: 'w-36', show: ({ online, lastSeen }) => <Status tone={online ? 'success' : 'neutral'}>{online ? 'Connected' : lastSeen ? 'Offline' : 'Never connected'}</Status> },
          { name: 'Last connected', width: 'w-44', isNumber: true, show: ({ lastSeen }) => (lastSeen ? dateTime(lastSeen) : '–') },
          { name: 'Added', width: 'w-44', isNumber: true, show: ({ createdAt }) => dateTime(createdAt) },
        ]} />}
      {browsers.isShown && <ApprovedBrowsers browsers={browsers} />}
      {isEditingAddress && <EditAddress onClose={() => setIsEditingAddress(false)} />}
      {isFollowing && <FollowAddress onClose={() => setIsFollowing(false)} />}
      {isAdding && <AddDevice onClose={() => setIsAdding(false)} onAdded={key => { setCreated(key); void reload() }} />}
      {created && <DeviceKeyModal created={created} onClose={() => setCreated(null)} />}
      {confirmation && <ConfirmModal confirmation={confirmation} onClose={() => setConfirmation(null)} />}
    </>
  )
}

export const DeviceKeyModal = ({ created: { name, file }, onClose }: { created: NewKey; onClose: () => void }) => (
  <KeyFileModal title={`Key file of ${name}`} file={file} fileName={`${name}.conf`} onClose={onClose}
    text="This file is a key to your VPS and is shown only once. Download it, bring it to that device, then delete the copy on this computer." />
)

/** Without `person` it lets the owner choose whose device it is. */
export function AddDevice({ person, onClose, onAdded }: { person?: Person; onClose: () => void; onAdded: (key: NewKey) => void }) {
  const [name, setName] = useState('')
  const [people, setPeople] = useState<Person[]>([])
  const [whose, setWhose] = useState(person?.id ?? 'owner')
  useEffect(() => { if (!person) api<Person[]>('/people').then(setPeople, () => {}) }, [person])
  const { isPending, run } = useAction()
  const close = useWhileShown(onClose)
  const add = () => run(async () => {
    const { file } = await api<{ file: string }>('/devices', 'POST', { name, person: whose })
    onAdded({ name, file })
    close()
  })
  return (
    <Modal title={person ? `Add device of ${person.name}` : 'Add device'} submitLabel="Add" isPending={isPending} onSubmit={add} onClose={onClose}>
      <LabelledField label="Device name" hint="Lowercase letters a to z, numbers and hyphens" placeholder="ipad" required maxLength={31} pattern="[a-z0-9][a-z0-9\-]*"
        autoComplete="off" autoCapitalize="none" spellCheck={false} value={name} onChange={e => setName(e.target.value)} />
      {people.length > 1 && <LabelledSelect label="Person" options={people.map(({ id, name, isOwner }) => ({ value: id, name: isOwner ? `${name} (you)` : name }))} value={whose} onChange={setWhose} />}
      <p>The device only opens the account of its person.</p>
    </Modal>
  )
}

function EditAddress({ onClose }: { onClose: () => void }) {
  const [endpoint, setEndpoint] = useState('')
  const { isPending, run } = useAction()
  const close = useWhileShown(onClose)
  useEffect(() => {
    void run(async () => {
      const now = (await api<{ endpoint: string }>('/endpoint')).endpoint
      setEndpoint(typed => typed || now) // the person may have been faster
    })
  }, [])
  const save = () => run(async () => { await api('/endpoint', 'PUT', { endpoint }); close() })
  return (
    <Modal title="VPS address" submitLabel="Save" isPending={isPending} onSubmit={save} onClose={onClose}>
      <LabelledField label="Addresses" hint="IPs or domain names, with commas between them. Devices try them from left to right, and get a new list by themselves the next time they connect. The address in your home network is added for you."
        placeholder="203.0.113.5, home.example.com" required autoComplete="off" autoCapitalize="none" spellCheck={false} value={endpoint} onChange={e => setEndpoint(e.target.value)} />
    </Modal>
  )
}

function FollowAddress({ onClose }: { onClose: () => void }) {
  const [state, setState] = useState<DynDNS | null>(null)
  const [name, setName] = useState('')
  const cloudflare = useCloudflare()
  const { isPending: isLoading, run } = useAction()
  const { isPending: isSaving, set, question, answer } = useSetDomain()
  const close = useWhileShown(onClose)
  const host = hostOf(name)
  // Save waits for this, because the name is empty until then, and saving that would turn it off. What somebody has typed
  // meanwhile stays, for the same reason.
  useEffect(() => { void run(async () => { const now = await api<DynDNS>('/dyndns'); setState(now); setName(typed => typed || now.name) }) }, [])
  const save = () => set({ name: host, path: '/dyndns', body: { name: host }, success: host ? 'Auto-update IP is on' : 'Auto-update IP is off', then: close })
  if (question) return <ConfirmModal confirmation={question} onClose={answer} />
  // What is on can be turned off without Cloudflare.
  const isPossible = !cloudflare.isMissing || !!state?.name
  return (
    <Modal title="Auto-update IP" submitLabel={isPossible ? 'Save' : undefined} isPending={isLoading || isSaving || !state || (cloudflare.isMissing && !!host)} onSubmit={save} onClose={onClose}>
      <p className="text-mini text-text-secondary">Your internet provider can change the IP of your home. The VPS then writes the new IP to a domain name on Cloudflare, so devices away from home can still find the VPS.</p>
      {state?.name && <p role="status" className="text-mini text-text-secondary">{state.error ?? (state.ip ? `Now points to ${state.ip}` : 'Checking…')}</p>}
      <CloudflareNotice cloudflare={cloudflare} />
      {isPossible && <DomainField label="Domain name" hint="A name that is not used for anything else. Leave empty to turn this off." placeholder="home.example.com" zones={cloudflare.zones} value={name} onChange={setName} />}
    </Modal>
  )
}
