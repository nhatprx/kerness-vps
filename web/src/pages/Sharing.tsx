import { useState } from 'react'
import { api, usePoll } from '../lib.ts'
import type { Person, ProjectList, Right, Site } from '../types.ts'
import { Button } from '../ui/Button.tsx'
import { Checkbox } from '../ui/Checkbox.tsx'
import { LabelledSelect } from '../ui/LabelledField.tsx'
import { Modal } from '../ui/Modal.tsx'
import { Loading, Notice } from '../ui/Notice.tsx'
import { Panel } from '../ui/Panel.tsx'
import { Select } from '../ui/Select.tsx'
import { Status } from '../ui/Status.tsx'
import { useAction, useWhileShown } from '../ui/useAction.ts'

// What people may do with instances that are not their own: the instances of a person, and the people of an instance.

const RIGHTS = [{ value: 'view', name: 'View' }, { value: 'manage', name: 'Manage' }]
export const RIGHT_NAMES: Record<Right, string> = { view: 'View', manage: 'Manage' }
const ABOUT = 'View shows the state, the usage and the domains. Manage also starts, stops and restarts an instance, and opens a terminal inside with full rights in it. For a static site, Manage changes and deploys it. Only you can add or remove domains.'

type Kind = 'project' | 'site'
type Rights = Record<string, Right>
interface Shared { kind: Kind; name: string; right: Right }

/** What is shared with somebody, without what is their own. */
export const sharedWith = ({ rights, own, siteRights, ownSites }: Pick<Person, 'rights' | 'own' | 'siteRights' | 'ownSites'>): Shared[] => {
  const of = (kind: Kind, given: Rights, theirs: string[]) => Object.entries(given).filter(([name]) => !theirs.includes(name)).map(([name, right]) => ({ kind, name, right }))
  return [...of('project', rights, own), ...of('site', siteRights, ownSites)].sort((a, b) => a.name.localeCompare(b.name) || a.kind.localeCompare(b.kind))
}

/** Gives a right on each of these, or takes it away with null. The server takes all rights of a person at once, so the newest ones are asked for first. */
async function giveRights(id: string, which: { kind: Kind; name: string }[], right: Right | null) {
  const person = (await api<Person[]>('/people')).find(one => one.id === id)
  if (!person) throw new Error('This person does not exist any more')
  const before = sharedWith(person)
  for (const [kind, path] of [['project', 'rights'], ['site', 'site-rights']] as const) {
    const names = which.filter(one => one.kind === kind).map(({ name }) => name)
    if (names.length === 0) continue
    const rights: Rights = Object.fromEntries(before.filter(one => one.kind === kind && !names.includes(one.name)).map(one => [one.name, one.right]))
    if (right) for (const name of names) rights[name] = right
    await api(`/people/${id}/${path}`, 'PUT', rights)
  }
}

interface RightRowProps { name: string; about: string; label: string; right: Right; isDisabled: boolean; onChange: (right: Right | null) => void }

const RightRow = ({ name, about, label, right, isDisabled, onChange }: RightRowProps) => (
  <li className="flex items-center justify-between gap-3 px-4 py-2.5">
    <div className="min-w-0">
      <p title={name} className="truncate text-mini text-text">{name}</p>
      <p className="truncate text-micro text-text-muted">{about}</p>
    </div>
    <div className="flex shrink-0 gap-2">
      <Select aria-label={`Right of ${label}`} className="w-26" options={RIGHTS} value={right} disabled={isDisabled} onChange={value => onChange(value as Right)} />
      <Button aria-label={`Remove ${label}`} disabled={isDisabled} onClick={() => onChange(null)}>Remove</Button>
    </div>
  </li>
)

interface PermissionsProps { person: { id: string; name: string }; /** The newest that is known about the person. */ now: Person | undefined; /** Right after the person was made. */ isNew?: boolean; onChanged: () => Promise<void>; onClose: () => void }

/** The instances that are shared with a person. Each change counts at once. */
export function Permissions({ person: { id, name }, now, isNew, onChanged, onClose }: PermissionsProps) {
  const { data: list, error } = usePoll<ProjectList>('/projects', 60_000)
  const { data: sites, error: sitesError } = usePoll<Site[]>('/sites', 60_000)
  const [isAdding, setIsAdding] = useState(false)
  const { isPending, run } = useAction()
  const shared = now ? sharedWith(now) : []
  const give = (which: { kind: Kind; name: string }[], right: Right | null) => run(async () => { try { await giveRights(id, which, right) } finally { await onChanged() } })
  const all: Choice[] = [
    ...(list?.projects ?? []).map(({ name, app }) => ({ id: `project ${name}`, name, type: app ? 'App' : 'Machine' })),
    ...(sites ?? []).map(({ name }) => ({ id: `site ${name}`, name, type: 'Static site' })),
  ].sort((a, b) => a.name.localeCompare(b.name) || a.type.localeCompare(b.type))
  /** What is gone, or cannot be listed right now, is still shown, so that it can be taken away. */
  const typeOf = ({ kind, name }: Shared) => all.find(one => one.id === `${kind} ${name}`)?.type ?? (kind === 'site' ? 'Static site' : list ? 'Does not exist any more' : 'Instance')
  const taken = new Set([...shared.map(({ kind, name }) => `${kind} ${name}`), ...(now?.own ?? []).map(name => `project ${name}`), ...(now?.ownSites ?? []).map(name => `site ${name}`)])
  const left = all.filter(one => !taken.has(one.id))

  if (isAdding) return (
    <PickModal title={`Share instances with ${name}`} what={['instance', 'instances']} choices={left} isPending={isPending} onClose={() => setIsAdding(false)}
      onPick={(ids, right) => give(ids.map(one => { const [kind, name] = one.split(' ') as [Kind, string]; return { kind, name } }), right)} />
  )
  return (
    <Modal title={isNew ? `Share instances with ${name}?` : `Permissions of ${name}`} size="medium" onSubmit={onClose} onClose={onClose} footer={<>
      <Button look={isNew && shared.length === 0 ? 'primary' : 'secondary'} disabled={left.length === 0} onClick={() => setIsAdding(true)}>Add instances</Button>
      <Button type="submit" look={isNew && shared.length === 0 ? 'secondary' : 'primary'}>{isNew && shared.length === 0 ? 'Not now' : 'Done'}</Button>
    </>}>
      {isNew && shared.length === 0 ? <p>{name} sees none of your instances yet, only those that they make. You can share some now, or later with Permissions in the list of people.</p>
        : <p>{ABOUT} A change counts at once.</p>}
      {(error ?? sitesError) && <Notice tone="danger">{error ?? sitesError}</Notice>}
      {shared.length > 0 ? <ul aria-label={`Shared with ${name}`} className="max-h-[50dvh] divide-y divide-line overflow-y-auto rounded-control border border-line">
        {shared.map(one => <RightRow key={`${one.kind} ${one.name}`} name={one.name} about={typeOf(one)} label={one.kind === 'site' ? `${one.name} (static site)` : one.name} right={one.right} isDisabled={isPending} onChange={right => give([one], right)} />)}
      </ul> : !isNew && <p className="rounded-control border border-line px-4 py-6 text-center text-text-muted">{list && sites && all.length === 0 ? 'There is nothing to share yet.' : 'Nothing is shared yet.'}</p>}
    </Modal>
  )
}

interface PeopleWithRightsProps { kind: Kind; name: string; /** The name of the person whose instance it is, or 'owner'. */ owner: string }

/** On the page of an instance, for the owner: who else may use it. */
export function PeopleWithRights({ kind, name, owner }: PeopleWithRightsProps) {
  const { data: people, error, reload } = usePoll<Person[]>('/people', 10_000)
  const [isAdding, setIsAdding] = useState(false)
  const { isPending, run } = useAction()
  const others = (people ?? []).filter(person => !person.isOwner)
  const rightOf = (person: Person) => sharedWith(person).find(one => one.kind === kind && one.name === name)?.right
  const isTheirs = ({ own, ownSites }: Person) => (kind === 'site' ? ownSites : own).includes(name)
  const given = others.filter(person => rightOf(person))
  const left = others.filter(person => !rightOf(person) && !isTheirs(person))
  const give = (ids: string[], right: Right | null) => run(async () => { try { for (const id of ids) await giveRights(id, [{ kind, name }], right) } finally { await reload() } })
  const about = ({ isDisabled }: Person) => (isDisabled ? 'Disabled, cannot sign in' : 'Developer')
  return (
    <>
      <Panel title="People" className="shrink-0" bodyClass="text-mini text-text-secondary" actions={<Button disabled={left.length === 0} onClick={() => setIsAdding(true)}>Add people</Button>}>
        {!people || error ? <div className="p-4"><Loading error={error} /></div>
          : others.length === 0 ? <p className="px-4 py-3">Only you can use this instance. To share it, first add somebody on the page <a href="#people" className="text-text underline underline-offset-2">People</a>.</p>
          : <p className="px-4 py-3">{given.length > 0 ? ABOUT : owner === 'owner' ? 'Only you can use this instance.' : `Only you and ${owner} can use this instance.`}</p>}
        {(given.length > 0 || others.some(isTheirs)) && <ul aria-label="People with rights" className="divide-y divide-line border-t border-line">
          {others.filter(isTheirs).map(person => <li key={person.id} className="flex items-center justify-between gap-3 px-4 py-2.5"><span className="truncate text-text">{person.name}</span><Status tone="neutral">Their own</Status></li>)}
          {given.map(person => <RightRow key={person.id} name={person.name} about={about(person)} label={person.name} right={rightOf(person)!} isDisabled={isPending} onChange={right => give([person.id], right)} />)}
        </ul>}
      </Panel>
      {isAdding && <PickModal title={`Share ${name}`} what={['person', 'people']} choices={left.map(person => ({ id: person.id, name: person.name, type: about(person) }))} isPending={isPending} onPick={give} onClose={() => setIsAdding(false)} />}
    </>
  )
}

interface Choice { id: string; name: string; type: string }
interface PickProps { title: string; /** One, and several. */ what: [string, string]; choices: Choice[]; isPending: boolean; onPick: (ids: string[], right: Right) => Promise<boolean>; onClose: () => void }

/** Several at once from a list that can be long, with one right for all of them. */
function PickModal({ title, what: [one, several], choices, isPending, onPick, onClose }: PickProps) {
  const [search, setSearch] = useState('')
  const [type, setType] = useState('')
  const [right, setRight] = useState<Right>('view')
  const [chosen, setChosen] = useState<string[]>([])
  const close = useWhileShown(onClose)
  const types = [...new Set(choices.map(choice => choice.type))].sort()
  const shown = choices.filter(choice => choice.name.includes(search.trim().toLowerCase()) && (type === '' || choice.type === type))
  const isAll = shown.length > 0 && shown.every(({ id }) => chosen.includes(id))
  const set = (ids: string[], isOn: boolean) => setChosen(old => (isOn ? [...new Set([...old, ...ids])] : old.filter(id => !ids.includes(id))))
  const add = async () => { if (await onPick(chosen, right)) close() }
  return (
    <Modal title={title} size="medium" submitLabel={chosen.length === 0 ? 'Add' : `Add ${chosen.length} ${chosen.length === 1 ? one : several}`}
      isPending={isPending || chosen.length === 0} onSubmit={add} onClose={onClose}>
      {choices.length > 5 && <div className="flex gap-2">
        <input type="search" aria-label="Search" placeholder="Search by name" className="field h-8 min-w-0 flex-1 px-3 text-mini" value={search} onChange={e => setSearch(e.target.value)} />
        {types.length > 1 && <Select aria-label="Kind" className="w-36 shrink-0" value={type} onChange={setType} options={[{ value: '', name: 'All kinds' }, ...types.map(value => ({ value, name: value }))]} />}
      </div>}
      <div className="overflow-hidden rounded-control border border-line">
        <div className="flex items-center justify-between gap-3 border-b border-line bg-panel px-4 py-2">
          <Checkbox isChecked={isAll} onChange={isOn => set(shown.map(({ id }) => id), isOn)}>{shown.length === choices.length ? `All ${several}` : `All ${shown.length} that fit`}</Checkbox>
          <span role="status" className="text-micro text-text-muted">{chosen.length} chosen</span>
        </div>
        <ul aria-label={several} className="h-64 overflow-y-auto py-1.5">
          {shown.length === 0 && <li className="px-4 py-6 text-center text-text-muted">Nothing fits.</li>}
          {shown.map(choice => <li key={choice.id} className="px-4 py-1.5"><Checkbox isChecked={chosen.includes(choice.id)} onChange={isOn => set([choice.id], isOn)}><span className="min-w-0 wrap-anywhere">{choice.name} <span className="text-text-muted">{choice.type}</span></span></Checkbox></li>)}
        </ul>
      </div>
      <LabelledSelect label={`Right on ${several === 'people' ? 'this instance' : 'all of them'}`} options={RIGHTS} value={right} onChange={value => setRight(value as Right)} />
      <p className="text-micro text-text-muted">{ABOUT} You can change it for each one later.</p>
    </Modal>
  )
}
