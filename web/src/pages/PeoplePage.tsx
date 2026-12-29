import { useState } from 'react'
import { api, usePoll } from '../lib.ts'
import type { Person, ProjectList, Right } from '../types.ts'
import type { Action } from '../ui/ActionMenu.tsx'
import { Button } from '../ui/Button.tsx'
import { ConfirmModal, type Confirmation } from '../ui/ConfirmModal.tsx'
import { LabelledField, LabelledSelect } from '../ui/LabelledField.tsx'
import { Modal } from '../ui/Modal.tsx'
import { Loading, Notice } from '../ui/Notice.tsx'
import { Status } from '../ui/Status.tsx'
import { Table, TwoLines } from '../ui/Table.tsx'
import { useAction, useWhileShown } from '../ui/useAction.ts'
import { AddDevice, DeviceKeyModal, type NewKey } from './DevicesPage.tsx'

const RIGHTS = [{ value: '', name: 'No access' }, { value: 'view', name: 'View' }, { value: 'manage', name: 'Manage' }]
const NAMES: Record<Right, string> = { view: 'View', manage: 'Manage' }

/** What the owner has to pass on. The server shows a password only once. */
interface Handover { name: string; password: string; isNew: boolean }

export function PeoplePage() {
  const { data, error, reload } = usePoll<Person[]>('/people', 10_000)
  const [isAdding, setIsAdding] = useState(false)
  const [sharing, setSharing] = useState<Person | null>(null)
  const [equipping, setEquipping] = useState<Person | null>(null)
  const [handover, setHandover] = useState<Handover | null>(null)
  const [key, setKey] = useState<NewKey | null>(null)
  const [confirmation, setConfirmation] = useState<Confirmation | null>(null)
  const { run } = useAction()
  const change = async (work: () => Promise<unknown>, success?: string) => { await run(work, success); await reload() }

  const actionsOf = (person: Person): Action[] => {
    const { id, name, isOwner, isDisabled } = person
    const signOut = { name: 'Sign out everywhere', onSelect: () => setConfirmation({
      title: isOwner ? 'Sign out everywhere?' : `Sign ${name} out everywhere?`, button: 'Sign out',
      text: isOwner ? 'You have to sign in again on all your devices, also on this one.' : 'They have to sign in again on all their devices, and their open terminals close.',
      action: async () => { await api(`/people/${id}/sign-out`, 'POST'); await reload() },
    }) }
    if (isOwner) return [signOut]
    return [
      { name: 'Permissions', onSelect: () => setSharing(person) },
      { name: 'Add device', onSelect: () => setEquipping(person) },
      { name: 'Reset password', onSelect: () => setConfirmation({
        title: `Reset the password of ${name}?`, button: 'Reset', text: 'They are signed out everywhere. You get a new temporary password to pass on.',
        action: async () => { setHandover({ name, isNew: false, ...await api<{ password: string }>(`/people/${id}/password`, 'POST') }); await reload() },
      }) },
      signOut,
      isDisabled
        ? { name: 'Enable', onSelect: () => { void change(() => api(`/people/${id}/state`, 'PUT', { disabled: false }), `${name} can sign in again`) } }
        : { name: 'Disable', onSelect: () => setConfirmation({
          title: `Disable ${name}?`, button: 'Disable', text: 'They are signed out right away, and their devices are refused until you enable them again. Their permissions are kept.',
          action: async () => { await api(`/people/${id}/state`, 'PUT', { disabled: true }); await reload() },
        }) },
      { name: 'Remove', onSelect: () => setConfirmation({
        title: `Remove ${name}?`, button: 'Remove', isDanger: true, typeName: name,
        text: 'They are signed out right away, and their devices and permissions are deleted. What they made in projects stays, so also check those for programs and passwords that they know.',
        action: async () => { try { await api(`/people/${id}`, 'DELETE') } finally { await reload() } },
      }) },
    ]
  }
  return (
    <>
      <div className="flex shrink-0 items-center justify-between gap-3">
        <p className="max-w-180 text-mini text-text-secondary">Members only see the projects that you share with them. The VPS itself, its settings and everything else is for you alone.</p>
        <Button look="primary" onClick={() => setIsAdding(true)}>Add person</Button>
      </div>
      {(!data || error) && <Loading error={error} />}
      {data && <Table label="People" items={data} idOf={({ id }) => id} nameOf={({ name }) => name} actionsOf={actionsOf} empty="No people yet."
        columns={[
          { name: 'Person', show: ({ name, isOwner }) => <TwoLines main={name} sub={isOwner ? 'You' : 'Member'} /> },
          { name: 'State', width: 'w-44', show: person => <PersonStatus person={person} /> },
          { name: 'Permissions', show: ({ isOwner, rights }) => (isOwner ? 'Everything'
            : Object.entries(rights).sort().map(([project, right]) => `${project} (${NAMES[right]})`).join(', ') || 'None') },
          { name: 'Devices', show: ({ devices }) => devices.join(', ') || 'None' },
        ]} />}
      {isAdding && <AddPerson onClose={() => setIsAdding(false)} onAdded={setHandover} onEnd={reload} onKey={setKey} />}
      {sharing && <Permissions person={sharing} onSaved={reload} onClose={() => setSharing(null)} />}
      {equipping && <AddDevice person={equipping} onClose={() => setEquipping(null)} onAdded={added => { setKey(added); void reload() }} />}
      {/* One after the other, so that the owner sees both. */}
      {handover ? <HandoverModal handover={handover} onClose={() => setHandover(null)} /> : key && <DeviceKeyModal created={key} onClose={() => setKey(null)} />}
      {confirmation && <ConfirmModal confirmation={confirmation} onClose={() => setConfirmation(null)} />}
    </>
  )
}

function PersonStatus({ person: { isDisabled, isTemporary } }: { person: Person }) {
  if (isDisabled) return <Status tone="neutral">Disabled</Status>
  return isTemporary ? <Status tone="warning">Temporary password</Status> : <Status tone="success">Active</Status>
}

interface AddProps { onAdded: (handover: Handover) => void; onKey: (key: NewKey) => void; onEnd: () => Promise<void>; onClose: () => void }

function AddPerson({ onAdded, onKey, onEnd, onClose }: AddProps) {
  const [name, setName] = useState('')
  const [rights, setRights] = useState<Record<string, Right>>({})
  const { isPending, run } = useAction()
  const close = useWhileShown(onClose)
  const add = async () => {
    await run(async () => {
      const { id, password } = await api<{ id: string; password: string }>('/people', 'POST', { name })
      // From here on the person exists, so the password must be shown whatever happens next.
      onAdded({ name, password, isNew: true })
      close()
      try {
        if (Object.keys(rights).length > 0) await api(`/people/${id}/rights`, 'PUT', rights)
        const device = `${name.slice(0, 24)}-first`
        onKey({ name: device, file: (await api<{ file: string }>('/devices', 'POST', { name: device, person: id })).file })
      } finally { await onEnd() }
    })
  }
  return (
    <Modal title="Add person" size="medium" submitLabel="Add" isPending={isPending} onSubmit={add} onClose={onClose}>
      <LabelledField label="Name" hint="They sign in with it. Lowercase letters a to z, numbers and hyphens" placeholder="lan" required maxLength={31} pattern="[a-z0-9][a-z0-9\-]*"
        autoComplete="off" autoCapitalize="none" spellCheck={false} value={name} onChange={e => setName(e.target.value)} />
      <RightFields rights={rights} onChange={setRights} />
    </Modal>
  )
}

function Permissions({ person: { id, name, rights: before }, onSaved, onClose }: { person: Person; onSaved: () => Promise<void>; onClose: () => void }) {
  const [rights, setRights] = useState(before)
  const { isPending, run } = useAction()
  const close = useWhileShown(onClose)
  const save = async () => {
    if (!await run(() => api(`/people/${id}/rights`, 'PUT', rights))) return
    await onSaved()
    close()
  }
  return (
    <Modal title={`Permissions of ${name}`} size="medium" submitLabel="Save" isPending={isPending} onSubmit={save} onClose={onClose}>
      <RightFields rights={rights} onChange={setRights} />
    </Modal>
  )
}

function RightFields({ rights, onChange }: { rights: Record<string, Right>; onChange: (rights: Record<string, Right>) => void }) {
  const { data, error } = usePoll<ProjectList>('/projects', 60_000)
  // Also those that are gone, or that cannot be listed right now, so they can be taken away.
  const names = [...new Set([...Object.keys(rights), ...(data?.projects.map(({ name }) => name) ?? [])])].sort()
  const set = (project: string, value: string) => {
    const { [project]: _, ...rest } = rights
    onChange(value ? { ...rest, [project]: value as Right } : rest)
  }
  return (
    <>
      <p>View shows the state, the usage and the domains of a project. Manage also starts, stops and restarts it, and opens a terminal inside with full rights in that project. Only you can add or remove domains.</p>
      {error && <Notice tone="danger">{error}</Notice>}
      {data && names.length === 0 && <p>There are no projects yet. You can share them later.</p>}
      {names.length > 0 && <div className="grid grid-cols-2 gap-4 max-sm:grid-cols-1">
        {names.map(project => <LabelledSelect key={project} label={project} options={RIGHTS} value={rights[project] ?? ''} onChange={value => set(project, value)} />)}
      </div>}
    </>
  )
}

function HandoverModal({ handover: { name, password, isNew }, onClose }: { handover: Handover; onClose: () => void }) {
  return (
    <Modal title={`Temporary password of ${name}`} onSubmit={onClose} onClose={onClose} footer={<Button type="submit" look="primary">{isNew ? 'Next: key file' : 'Done'}</Button>}>
      <p className="rounded-control border border-line bg-control px-3 py-2 font-mono text-small break-all text-text select-all">{password}</p>
      <p>It is shown only once, works for 3 days, and {name} has to replace it at the first sign-in.</p>
      <p>{isNew ? 'Next you get the key file of their first device. Pass the two on in different ways, for example the file on a USB stick and the password by phone. Whoever gets only one of them cannot get in.' : 'Tell it to them in person or by phone.'}</p>
    </Modal>
  )
}
