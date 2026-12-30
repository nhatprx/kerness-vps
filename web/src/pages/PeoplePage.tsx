import { useState } from 'react'
import { api, usePoll } from '../lib.ts'
import type { Addresses, Allowance, Person, ProjectList, Right } from '../types.ts'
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
import { doorOf } from './AddressParts.tsx'
import { sumOf } from './ProjectForms.tsx'

const RIGHTS = [{ value: '', name: 'No access' }, { value: 'view', name: 'View' }, { value: 'manage', name: 'Manage' }]
const NAMES: Record<Right, string> = { view: 'View', manage: 'Manage' }

/** As typed. */
type Draft = Record<keyof Allowance, string>
const NONE: Allowance = { projects: 0, cpu: 0, memoryGB: 0, diskGB: 0 }
/** A start for somebody new: enough for a few small apps. */
const USUAL: Allowance = { projects: 3, cpu: 4, memoryGB: 4, diskGB: 60 }
const draftOf = (allowance: Allowance) => Object.fromEntries(Object.entries(allowance).map(([key, value]) => [key, String(value)])) as Draft
const allowanceOf = ({ projects, cpu, memoryGB, diskGB }: Draft): Allowance => ({ projects: Number(projects), cpu: Number(cpu), memoryGB: Number(memoryGB), diskGB: Number(diskGB) })
const isDeveloper = ({ limits }: Person) => (limits?.projects ?? 0) > 0
const textOf = ({ projects, cpu, memoryGB, diskGB }: Allowance) => `${projects} project${projects === 1 ? '' : 's'}, ${cpu} CPU, ${memoryGB} GB RAM, ${diskGB} GB disk`

/** What the owner has to pass on. The server shows a password only once. */
interface Handover { name: string; password: string; isNew: boolean }

export function PeoplePage() {
  const { data, error, reload } = usePoll<Person[]>('/people', 10_000)
  const [isAdding, setIsAdding] = useState(false)
  const { data: list, reload: reloadProjects } = usePoll<ProjectList>('/projects', 30_000)
  const { data: addresses } = usePoll<Addresses>('/addresses', 60_000)
  const [allowing, setAllowing] = useState<Person | null>(null)
  const [sharing, setSharing] = useState<Person | null>(null)
  const [equipping, setEquipping] = useState<Person | null>(null)
  const [handover, setHandover] = useState<Handover | null>(null)
  const [key, setKey] = useState<NewKey | null>(null)
  const [confirmation, setConfirmation] = useState<Confirmation | null>(null)
  const { run } = useAction()
  /** null while the projects are not known. */
  const usedBy = ({ own }: Person) => list && sumOf(list.projects.filter(({ name }) => own?.includes(name)))
  const dev = addresses?.base ? doorOf(addresses.doors, 'dev') : undefined
  const change = async (work: () => Promise<unknown>, success?: string) => { await run(work, success); await reload() }

  const actionsOf = (person: Person): Action[] => {
    const { id, name, isOwner, isDisabled, secondStep } = person
    const signOut = { name: 'Sign out everywhere', onSelect: () => setConfirmation({
      title: isOwner ? 'Sign out everywhere?' : `Sign ${name} out everywhere?`, button: 'Sign out',
      text: isOwner ? 'You have to sign in again on all your devices, also on this one.' : 'They have to sign in again on all their devices, and their open terminals close.',
      action: async () => { await api(`/people/${id}/sign-out`, 'POST'); await reload() },
    }) }
    if (isOwner) return [signOut]
    return [
      { name: 'Own projects', onSelect: () => setAllowing(person) },
      { name: 'Permissions', onSelect: () => setSharing(person) },
      { name: 'Add device', onSelect: () => setEquipping(person) },
      { name: 'Reset password', onSelect: () => setConfirmation({
        title: `Reset the password of ${name}?`, button: 'Reset', text: 'They are signed out everywhere. You get a new temporary password to pass on.',
        action: async () => { setHandover({ name, isNew: false, ...await api<{ password: string }>(`/people/${id}/password`, 'POST') }); await reload() },
      }) },
      ...(secondStep ? [{ name: 'Reset second step', onSelect: () => setConfirmation({
        title: `Reset the second step of ${name}?`, button: 'Reset',
        text: 'For when they have lost their phone and their recovery codes. They are signed out over the internet, and set up a new app the next time they sign in there. First make sure that it is really them who asks.',
        action: async () => { await api(`/people/${id}/second-step`, 'DELETE'); await reload() },
      }) }] : []),
      signOut,
      isDisabled
        ? { name: 'Enable', onSelect: () => { void change(() => api(`/people/${id}/state`, 'PUT', { disabled: false }), `${name} can sign in again`) } }
        : { name: 'Disable', onSelect: () => setConfirmation({
          title: `Disable ${name}?`, button: 'Disable', text: 'They are signed out right away, and their devices are refused until you enable them again. Their permissions are kept.',
          action: async () => { await api(`/people/${id}/state`, 'PUT', { disabled: true }); await reload() },
        }) },
      { name: 'Remove', onSelect: () => setConfirmation({
        title: `Remove ${name}?`, button: 'Remove', isDanger: true, typeName: name,
        text: `They are signed out right away, and their devices and permissions are deleted.${person.own?.length ? ` Their projects (${person.own.join(', ')}) keep running and are yours from then on.` : ''} What they made in projects stays, so also check those for programs and passwords that they know.`,
        action: async () => { try { await api(`/people/${id}`, 'DELETE') } finally { await reload() } },
      }) },
    ]
  }
  return (
    <>
      <div className="flex shrink-0 items-center justify-between gap-3">
        <p className="max-w-180 text-mini text-text-secondary">Members only see the projects that you share with them. Developers can also create their own, as far as you allow. The VPS itself, its settings and everything else is for you alone.</p>
        <Button look="primary" onClick={() => setIsAdding(true)}>Add person</Button>
      </div>
      {(!data || error) && <Loading error={error} />}
      {data && <Table label="People" items={data} idOf={({ id }) => id} nameOf={({ name }) => name} actionsOf={actionsOf} empty="No people yet."
        columns={[
          { name: 'Person', show: person => <TwoLines main={person.name} sub={person.isOwner ? 'You' : isDeveloper(person) ? 'Developer' : 'Member'} /> },
          { name: 'State', width: 'w-44', show: person => <PersonStatus person={person} /> },
          { name: 'Own projects', width: 'w-56', show: person => <OwnProjects person={person} used={usedBy(person)} /> },
          { name: 'Permissions', show: ({ isOwner, rights, own }) => (isOwner ? 'Everything'
            : Object.entries(rights).filter(([project]) => !own?.includes(project)).sort().map(([project, right]) => `${project} (${NAMES[right]})`).join(', ') || 'None') },
          { name: 'Devices', show: ({ devices }) => devices.join(', ') || 'None' },
        ]} />}
      {allowing && <OwnProjectsModal person={allowing} used={usedBy(allowing)} onSaved={async () => { await Promise.all([reload(), reloadProjects()]) }} onClose={() => setAllowing(null)} />}
      {isAdding && <AddPerson onClose={() => setIsAdding(false)} onAdded={setHandover} onEnd={reload} onKey={setKey} />}
      {sharing && <Permissions person={sharing} onSaved={reload} onClose={() => setSharing(null)} />}
      {equipping && <AddDevice person={equipping} onClose={() => setEquipping(null)} onAdded={added => { setKey(added); void reload() }} />}
      {/* One after the other, so that the owner sees both. */}
      {handover ? <HandoverModal handover={handover} address={dev?.isOn ? dev.name : ''} onClose={() => setHandover(null)} /> : key && <DeviceKeyModal created={key} onClose={() => setKey(null)} />}
      {confirmation && <ConfirmModal confirmation={confirmation} onClose={() => setConfirmation(null)} />}
    </>
  )
}

/** Used of allowed, for a developer. */
function OwnProjects({ person, used }: { person: Person; used: Allowance | null }) {
  const { isOwner, limits } = person
  if (isOwner) return 'No limit'
  if (!limits || !isDeveloper(person)) return person.own?.join(', ') || 'None'
  const of = (key: keyof Allowance, unit: string) => `${used ? used[key] : '–'} / ${limits[key]} ${unit}`
  const sub = [of('cpu', 'CPU'), of('memoryGB', 'GB'), of('diskGB', 'GB disk')].join(' · ')
  return <TwoLines main={of('projects', limits.projects === 1 ? 'project' : 'projects')} sub={sub} />
}

function PersonStatus({ person: { isDisabled, isTemporary } }: { person: Person }) {
  if (isDisabled) return <Status tone="neutral">Disabled</Status>
  return isTemporary ? <Status tone="warning">Temporary password</Status> : <Status tone="success">Active</Status>
}

interface AddProps { onAdded: (handover: Handover) => void; onKey: (key: NewKey) => void; onEnd: () => Promise<void>; onClose: () => void }

function AddPerson({ onAdded, onKey, onEnd, onClose }: AddProps) {
  const [name, setName] = useState('')
  const [rights, setRights] = useState<Record<string, Right>>({})
  const [isDev, setIsDev] = useState(false)
  const [draft, setDraft] = useState(() => draftOf(USUAL))
  const { isPending, run } = useAction()
  const close = useWhileShown(onClose)
  const add = async () => {
    await run(async () => {
      const { id, password } = await api<{ id: string; password: string }>('/people', 'POST', { name })
      // From here on the person exists, so the password must be shown whatever happens next.
      onAdded({ name, password, isNew: true })
      close()
      try {
        if (isDev) await api(`/people/${id}/limits`, 'PUT', allowanceOf(draft))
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
      <LabelledSelect label="What they do" value={isDev ? 'dev' : 'member'} onChange={value => setIsDev(value === 'dev')}
        options={[{ value: 'member', name: 'Member: only the projects that you share' }, { value: 'dev', name: 'Developer: also creates projects of their own' }]} />
      {isDev && <AllowanceFields draft={draft} onChange={setDraft} />}
      <RightFields rights={rights} onChange={setRights} />
    </Modal>
  )
}

function AllowanceFields({ draft, onChange }: { draft: Draft; onChange: (draft: Draft) => void }) {
  const field = (key: keyof Allowance, label: string, max: number) => (
    <LabelledField label={label} type="number" required min={0} max={max} step={1} value={draft[key]} onChange={e => onChange({ ...draft, [key]: e.target.value })} />
  )
  return (
    <fieldset className="min-w-0">
      <legend className="mb-3">For all their own projects together:</legend>
      <div className="grid grid-cols-4 gap-4 max-sm:grid-cols-2">{field('projects', 'Projects', 100)}{field('cpu', 'CPU', 1000)}{field('memoryGB', 'RAM, GB', 10_000)}{field('diskGB', 'Disk, GB', 100_000)}</div>
    </fieldset>
  )
}

interface OwnProjectsProps { person: Person; used: Allowance | null; onSaved: () => Promise<void>; onClose: () => void }

function OwnProjectsModal({ person, used, onSaved, onClose }: OwnProjectsProps) {
  const { id, name, limits } = person
  const [draft, setDraft] = useState(() => draftOf(isDeveloper(person) ? limits! : limits?.cpu ? { ...limits, projects: 0 } : NONE))
  const { isPending, run } = useAction()
  const close = useWhileShown(onClose)
  const save = async () => {
    if (!await run(() => api(`/people/${id}/limits`, 'PUT', allowanceOf(draft)))) return
    await onSaved()
    close()
  }
  return (
    <Modal title={`Own projects of ${name}`} size="medium" submitLabel="Save" isPending={isPending} onSubmit={save} onClose={onClose}>
      <p>{name} can create projects within these limits, and publish them under your domain. With 0 projects they only use what you share with them.</p>
      <AllowanceFields draft={draft} onChange={setDraft} />
      {used && used.projects > 0 && <p>In use now: <span className="text-text">{textOf(used)}</span>. With less than that, their projects stay as they are, but they cannot create another one or make one larger.</p>}
      {!isDeveloper(person) && <div><Button onClick={() => setDraft(draftOf(USUAL))}>Fill in a usual start</Button></div>}
    </Modal>
  )
}

function Permissions({ person: { id, name, own = [], rights: before }, onSaved, onClose }: { person: Person; onSaved: () => Promise<void>; onClose: () => void }) {
  // Their own projects are always theirs to manage.
  const [rights, setRights] = useState(() => Object.fromEntries(Object.entries(before).filter(([project]) => !own.includes(project))))
  const { isPending, run } = useAction()
  const close = useWhileShown(onClose)
  const save = async () => {
    if (!await run(() => api(`/people/${id}/rights`, 'PUT', rights))) return
    await onSaved()
    close()
  }
  return (
    <Modal title={`Permissions of ${name}`} size="medium" submitLabel="Save" isPending={isPending} onSubmit={save} onClose={onClose}>
      <RightFields rights={rights} own={own} onChange={setRights} />
    </Modal>
  )
}

function RightFields({ rights, own = [], onChange }: { rights: Record<string, Right>; own?: string[]; onChange: (rights: Record<string, Right>) => void }) {
  const { data, error } = usePoll<ProjectList>('/projects', 60_000)
  // Also those that are gone, or that cannot be listed right now, so they can be taken away.
  const names = [...new Set([...Object.keys(rights), ...(data?.projects.map(({ name }) => name) ?? [])])].filter(name => !own.includes(name)).sort()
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

function HandoverModal({ handover: { name, password, isNew }, address, onClose }: { handover: Handover; address: string; onClose: () => void }) {
  return (
    <Modal title={`Temporary password of ${name}`} onSubmit={onClose} onClose={onClose} footer={<Button type="submit" look="primary">{isNew ? 'Next: key file' : 'Done'}</Button>}>
      <p className="rounded-control border border-line bg-control px-3 py-2 font-mono text-small break-all text-text select-all">{password}</p>
      <p>It is shown only once, works for 3 days, and {name} has to replace it at the first sign-in.</p>
      {address && <p>They can sign in in any browser at <span className="text-text wrap-anywhere">https://{address}</span>, and set up an authenticator app there. The key file is for vps-connect, without that address.</p>}
      <p>{isNew ? 'Next you get the key file of their first device. Pass the two on in different ways, for example the file on a USB stick and the password by phone. Whoever gets only one of them cannot get in.' : 'Tell it to them in person or by phone.'}</p>
    </Modal>
  )
}
