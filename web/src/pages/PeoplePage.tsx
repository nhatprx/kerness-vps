import { useState } from 'react'
import { api, usePoll } from '../lib.ts'
import type { Addresses, Allowance, FunctionAllowance, Person, ProjectLimits, ProjectList, Site } from '../types.ts'
import type { Action } from '../ui/ActionMenu.tsx'
import { Button } from '../ui/Button.tsx'
import { ConfirmModal, type Confirmation } from '../ui/ConfirmModal.tsx'
import { LabelledField } from '../ui/LabelledField.tsx'
import { Modal } from '../ui/Modal.tsx'
import { Loading } from '../ui/Notice.tsx'
import { Status } from '../ui/Status.tsx'
import { Table, TwoLines } from '../ui/Table.tsx'
import { useAction, useWhileShown } from '../ui/useAction.ts'
import { AddDevice, DeviceKeyModal, type NewKey } from './DevicesPage.tsx'
import { doorOf } from './AddressParts.tsx'
import { Ceilings, plus } from './Ceilings.tsx'
import { sumOf } from './ProjectForms.tsx'
import { Permissions, RIGHT_NAMES, sharedWith } from './Sharing.tsx'

/** As typed. */
type Draft = Record<keyof Allowance, string>
const NONE: Allowance = { projects: 0, cpu: 0, memoryGB: 0, diskGB: 0 }
/** What the server gives to somebody new when nobody says otherwise. */
const USUAL: Allowance = { projects: 2, cpu: 2, memoryGB: 4, diskGB: 40 }
const draftOf = (allowance: Allowance) => Object.fromEntries(Object.entries(allowance).map(([key, value]) => [key, String(value)])) as Draft
const allowanceOf = ({ projects, cpu, memoryGB, diskGB }: Draft): Allowance => ({ projects: Number(projects), cpu: Number(cpu), memoryGB: Number(memoryGB), diskGB: Number(diskGB) })
const NO_FUNCTIONS: FunctionAllowance = { count: 0, cpu: 0, memoryGB: 0, diskGB: 0 }
const USUAL_FUNCTIONS: FunctionAllowance = { count: 10, cpu: 1, memoryGB: 1, diskGB: 5 }
type FunctionDraft = Record<keyof FunctionAllowance, string>
const functionDraftOf = ({ count, cpu, memoryGB, diskGB }: FunctionAllowance): FunctionDraft => ({ count: String(count), cpu: String(cpu), memoryGB: String(memoryGB), diskGB: String(diskGB) })
const functionAllowanceOf = ({ count, cpu, memoryGB, diskGB }: FunctionDraft): FunctionAllowance => ({ count: Number(count), cpu: Number(cpu), memoryGB: Number(memoryGB), diskGB: Number(diskGB) })
/** Somebody without projects of their own only works on what is shared with them. */
const isMaker = ({ limits }: Person) => (limits?.projects ?? 0) > 0
const most = (a: ProjectLimits, b: ProjectLimits): ProjectLimits => ({ cpu: Math.max(a.cpu, b.cpu), memoryGB: Math.max(a.memoryGB, b.memoryGB), diskGB: Math.max(a.diskGB, b.diskGB) })
const textOf = ({ projects, cpu, memoryGB, diskGB }: Allowance) => `${projects} project${projects === 1 ? '' : 's'}, ${cpu} CPU, ${memoryGB} GB RAM, ${diskGB} GB disk`

/** What the owner has to pass on. The server shows a password only once. */
interface Handover { name: string; password: string; isNew: boolean }

export function PeoplePage() {
  const { data, error, reload } = usePoll<Person[]>('/people', 10_000)
  const [isAdding, setIsAdding] = useState(false)
  const { data: list, reload: reloadProjects } = usePoll<ProjectList>('/projects', 30_000)
  const { data: addresses } = usePoll<Addresses>('/addresses', 60_000)
  const [allowing, setAllowing] = useState<Person | null>(null)
  const [sharing, setSharing] = useState<{ id: string; name: string; isNew?: boolean } | null>(null)
  const [equipping, setEquipping] = useState<Person | null>(null)
  const [handover, setHandover] = useState<Handover | null>(null)
  const [key, setKey] = useState<NewKey | null>(null)
  const [confirmation, setConfirmation] = useState<Confirmation | null>(null)
  const { run } = useAction()
  const { data: sites } = usePoll<Site[]>('/sites', 30_000)
  /** null while the projects and sites are not known. */
  const usedBy = ({ own, ownSites }: Person) => list && sites && sumOf(list.projects.filter(({ name }) => own.includes(name)), sites.filter(({ name }) => ownSites.includes(name)))
  /** What everybody but one person may use: the limits of the people, and the projects of the owner. */
  const promised = (except?: Person): ProjectLimits | null => list && (data ?? []).filter(({ id, isOwner }) => !isOwner && id !== except?.id)
    .reduce<ProjectLimits>((sum, person) => plus(sum, most(person.limits ?? NONE, usedBy(person) ?? NONE)), sumOf(list.projects.filter(({ name }) => !data?.some(({ own }) => own.includes(name)))))
  const dev = addresses?.base ? doorOf(addresses.doors, 'dev') : undefined
  const change = async (work: () => Promise<unknown>, success?: string) => { await run(work, success); await reload() }

  /** The list may be some seconds old, and this has to name all that changes hands. */
  const askRemove = (person: Person) => run(async () => {
    const { id, name, own, ownSites, ownFunctions: functions = [] } = (await api<Person[]>('/people')).find(({ id }) => id === person.id) ?? person
    const theirs = [...own, ...ownSites]
    setConfirmation({
      title: `Remove ${name}?`, button: 'Remove', isDanger: true, typeName: name,
      text: `They are signed out right away, and their devices and permissions are deleted.${theirs.length > 0 ? ` Their instances (${theirs.join(', ')}) keep running and are yours from then on.` : ''}${functions.length > 0 ? ` Their functions (${functions.join(', ')}) stay as they are, with their addresses and schedules, and are yours from then on.` : ''} What they made in instances stays, so also check those for programs and passwords that they know.`,
      action: async () => { try { await api(`/people/${id}`, 'DELETE') } finally { await reload() } },
    })
  })
  const actionsOf = (person: Person): Action[] => {
    const { id, name, isOwner, isDisabled, secondStep } = person
    const signOut = { name: 'Sign out everywhere', onSelect: () => setConfirmation({
      title: isOwner ? 'Sign out everywhere?' : `Sign ${name} out everywhere?`, button: 'Sign out',
      text: isOwner ? 'You have to sign in again on all your devices, also on this one, and your keys for agents end.' : 'They have to sign in again on all their devices, their open terminals close, and their keys for agents end.',
      action: async () => { await api(`/people/${id}/sign-out`, 'POST'); await reload() },
    }) }
    if (isOwner) return [signOut]
    return [
      { name: 'Limits', onSelect: () => setAllowing(person) },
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
      { name: 'Remove', onSelect: () => { void askRemove(person) } },
    ]
  }
  return (
    <>
      <div className="flex shrink-0 items-center justify-between gap-3">
        <p className="max-w-180 text-mini text-text-secondary">People create instances of their own, as far as you allow, and see those that you share with them. The VPS itself, its settings and everything else is for you alone.</p>
        <Button look="primary" onClick={() => setIsAdding(true)}>Add person</Button>
      </div>
      {(!data || error) && <Loading error={error} />}
      {data && <Table label="People" items={data} idOf={({ id }) => id} nameOf={({ name }) => name} actionsOf={actionsOf} empty="No people yet."
        columns={[
          { name: 'Person', show: person => <TwoLines main={person.name} sub={person.isOwner ? 'You' : 'Developer'} /> },
          { name: 'State', width: 'w-44', show: person => <PersonStatus person={person} /> },
          { name: 'Own instances', width: 'w-56', show: person => <OwnThings person={person} used={usedBy(person)} /> },
          { name: 'Functions', width: 'w-44', show: ({ isOwner, functionLimits: most }) => (isOwner ? 'No limit' : !most ? '–' : most.count === 0 ? 'None' : <TwoLines main={`At most ${most.count}`} sub={`${most.cpu} CPU · ${most.memoryGB} GB · ${most.diskGB} GB disk`} />) },
          { name: 'Shared with them', show: person => <SharedThings person={person} /> },
          { name: 'Devices', show: ({ devices }) => devices.join(', ') || 'None' },
        ]} />}
      {allowing && <LimitsOfPerson person={allowing} used={usedBy(allowing)} others={promised(allowing)} vps={list?.capacity} onSaved={async () => { await Promise.all([reload(), reloadProjects()]) }} onClose={() => setAllowing(null)} />}
      {isAdding && <AddPerson others={promised()} vps={list?.capacity} onClose={() => setIsAdding(false)} onEnd={reload} onKey={setKey}
        onAdded={(id, handed) => { setHandover(handed); if (list && sites && list.projects.length + sites.length > 0) setSharing({ id, name: handed.name, isNew: true }) }} />}
      {equipping && <AddDevice person={equipping} onClose={() => setEquipping(null)} onAdded={added => { setKey(added); void reload() }} />}
      {/* One after the other, so that the owner sees each of them. */}
      {handover ? <HandoverModal handover={handover} address={dev?.isOn ? dev.name : ''} onClose={() => setHandover(null)} />
        : key ? <DeviceKeyModal created={key} onClose={() => setKey(null)} />
        : sharing && <Permissions person={sharing} isNew={sharing.isNew} now={data?.find(({ id }) => id === sharing.id)} onChanged={reload} onClose={() => setSharing(null)} />}
      {confirmation && <ConfirmModal confirmation={confirmation} onClose={() => setConfirmation(null)} />}
    </>
  )
}

/** One by its name, and several by their number. */
function SharedThings({ person }: { person: Person }) {
  if (person.isOwner) return 'Everything'
  const shared = sharedWith(person), names = shared.map(({ name, right }) => `${name} (${RIGHT_NAMES[right]})`).join(', ')
  return shared.length > 1 ? <TwoLines main={`${shared.length} instances`} sub={names} /> : <span title={names}>{names || 'None'}</span>
}

/** Used of allowed. */
function OwnThings({ person, used }: { person: Person; used: Allowance | null }) {
  const { isOwner, limits } = person
  if (isOwner) return 'No limit'
  if (!limits || !isMaker(person)) return [...person.own, ...person.ownSites].join(', ') || 'None'
  const of = (key: keyof Allowance, unit: string) => `${used ? used[key] : '–'} / ${limits[key]} ${unit}`
  const sub = [of('cpu', 'CPU'), of('memoryGB', 'GB'), of('diskGB', 'GB disk')].join(' · ')
  return <TwoLines main={of('projects', limits.projects === 1 ? 'project' : 'projects')} sub={sub} />
}

function PersonStatus({ person: { isDisabled, isTemporary } }: { person: Person }) {
  if (isDisabled) return <Status tone="neutral">Disabled</Status>
  return isTemporary ? <Status tone="warning">Temporary password</Status> : <Status tone="success">Active</Status>
}

/** `others` is what everybody else may use of the VPS. Both are missing while the projects are not known. */
interface Room { others: ProjectLimits | null; vps: ProjectList['capacity'] | undefined }
interface AddProps extends Room { onAdded: (id: string, handover: Handover) => void; onKey: (key: NewKey) => void; onEnd: () => Promise<void>; onClose: () => void }

function AddPerson({ others, vps, onAdded, onKey, onEnd, onClose }: AddProps) {
  const [name, setName] = useState('')
  const [draft, setDraft] = useState(() => draftOf(USUAL))
  const [functions, setFunctions] = useState(() => functionDraftOf(USUAL_FUNCTIONS))
  const { isPending, run } = useAction()
  const close = useWhileShown(onClose)
  const add = async () => {
    await run(async () => {
      const { id, password } = await api<{ id: string; password: string }>('/people', 'POST', { name, limits: allowanceOf(draft), functionLimits: functionAllowanceOf(functions) })
      // From here on the person exists, so the password must be shown whatever happens next.
      onAdded(id, { name, password, isNew: true })
      close()
      try {
        const device = `${name.slice(0, 24)}-first`
        onKey({ name: device, file: (await api<{ file: string }>('/devices', 'POST', { name: device, person: id })).file })
      } finally { await onEnd() }
    })
  }
  return (
    <Modal title="Add person" size="medium" submitLabel="Add" isPending={isPending} onSubmit={add} onClose={onClose}>
      <LabelledField label="Name" hint="They sign in with it. Lowercase letters a to z, numbers and hyphens" placeholder="lan" required maxLength={31} pattern="[a-z0-9][a-z0-9\-]*"
        autoComplete="off" autoCapitalize="none" spellCheck={false} value={name} onChange={e => setName(e.target.value)} />
      <AllowanceFields draft={draft} others={others} vps={vps} onChange={setDraft} />
      <FunctionAllowanceFields draft={functions} onChange={setFunctions} />
    </Modal>
  )
}

function AllowanceFields({ draft, others, vps, onChange }: Room & { draft: Draft; onChange: (draft: Draft) => void }) {
  const field = (key: keyof Allowance, label: string, max: number) => (
    <LabelledField label={label} type="number" required min={0} max={max} step={1} value={draft[key]} onChange={e => onChange({ ...draft, [key]: e.target.value })} />
  )
  return (
    <fieldset className="min-w-0">
      <legend className="mb-3">For all their own instances together. With 0 instances, they only use what you share with them:</legend>
      <div className="grid grid-cols-4 gap-4 max-sm:grid-cols-2">{field('projects', 'Instances', 100)}{field('cpu', 'CPU', 1000)}{field('memoryGB', 'RAM, GB', 10_000)}{field('diskGB', 'Disk, GB', 100_000)}</div>
      {others && vps && <div className="mt-3 flex flex-col gap-3"><Ceilings what="they" sum={plus(others, allowanceOf(draft))} vps={vps} /></div>}
    </fieldset>
  )
}

function FunctionAllowanceFields({ draft, onChange }: { draft: FunctionDraft; onChange: (draft: FunctionDraft) => void }) {
  /** A machine for them has at least 5 GB. */
  const least = (key: keyof FunctionAllowance) => (key === 'count' || Number(draft.count) === 0 ? 0 : key === 'diskGB' ? 5 : 1)
  const field = (key: keyof FunctionAllowance, label: string, max: number) => (
    <LabelledField label={label} type="number" required min={least(key)} max={max} step={1} value={draft[key]} onChange={e => onChange({ ...draft, [key]: e.target.value })} />
  )
  return (
    <fieldset className="min-w-0">
      <legend className="mb-3">For all their functions together, apart from the above. They only take CPU and RAM while somebody calls them:</legend>
      <div className="grid grid-cols-4 gap-4 max-sm:grid-cols-2">{field('count', 'Functions', 1000)}{field('cpu', 'Their CPU', 1000)}{field('memoryGB', 'Their RAM, GB', 10_000)}{field('diskGB', 'Their disk, GB', 100_000)}</div>
    </fieldset>
  )
}

interface LimitsOfPersonProps extends Room { person: Person; used: Allowance | null; onSaved: () => Promise<void>; onClose: () => void }

function LimitsOfPerson({ person, used, others, vps, onSaved, onClose }: LimitsOfPersonProps) {
  const { id, name, limits, functionLimits } = person
  const [draft, setDraft] = useState(() => draftOf(limits ?? NONE))
  const [functions, setFunctions] = useState(() => functionDraftOf(functionLimits ?? NO_FUNCTIONS))
  const hasChanged = JSON.stringify(functions) !== JSON.stringify(functionDraftOf(functionLimits ?? NO_FUNCTIONS))
  const { isPending, run } = useAction()
  const close = useWhileShown(onClose)
  const save = async () => {
    const isSaved = await run(async () => {
      await api(`/people/${id}/limits`, 'PUT', allowanceOf(draft))
      if (hasChanged) await api(`/people/${id}/function-limits`, 'PUT', functionAllowanceOf(functions))
    })
    if (!isSaved) return
    await onSaved()
    close()
  }
  return (
    <Modal title={`Limits of ${name}`} size="medium" submitLabel="Save" isPending={isPending} onSubmit={save} onClose={onClose}>
      <p>{name} can create instances within these limits, and publish them under your domain. A static site counts as one instance, and with its disk.</p>
      <AllowanceFields draft={draft} others={others} vps={vps} onChange={setDraft} />
      {used && used.projects > 0 && <p>In use now: <span className="text-text">{textOf(used)}</span>. With less than that, what they have stays as it is, but they cannot create anything else or make an instance larger.</p>}
      {!isMaker(person) && <div><Button onClick={() => setDraft(draftOf(USUAL))}>Fill in a usual start</Button></div>}
      {functionLimits && <FunctionAllowanceFields draft={functions} onChange={setFunctions} />}
    </Modal>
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
