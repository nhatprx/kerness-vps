import { useState } from 'react'
import { api, dateTime } from '../lib.ts'
import type { Addresses, AllowedAddress, Door, SecondStep } from '../types.ts'
import { Button } from '../ui/Button.tsx'
import { ConfirmModal, type Confirmation } from '../ui/ConfirmModal.tsx'
import { Modal } from '../ui/Modal.tsx'
import { Notice } from '../ui/Notice.tsx'
import { Panel } from '../ui/Panel.tsx'
import { Status } from '../ui/Status.tsx'
import { Switch } from '../ui/Switch.tsx'
import { useAction, useWhileShown } from '../ui/useAction.ts'
import { DoorLink, doorOf, DoorState, LOCAL, useAllowForm, useBaseForm } from './AddressParts.tsx'
import { SecondStepModal } from './SecondStepModal.tsx'

/** `isAtDoor`: the owner is here over the internet, so some of this can lock them out. */
interface Props { state: Addresses; isAtDoor: boolean; onChanged: () => Promise<void> }

const WAY_BACK = `${LOCAL} keeps working on your connected devices.`

export function AddressPanels({ state, isAtDoor, onChanged }: Props) {
  if (!state.base) return <BaseForm state={state} onChanged={onChanged} />
  return (
    <>
      <Doors state={state} isAtDoor={isAtDoor} onChanged={onChanged} />
      <Allowed state={state} onChanged={onChanged} />
    </>
  )
}

function BaseForm({ state, onChanged }: { state: Addresses; onChanged: () => Promise<void> }) {
  const { fields, submit, isPending, question, answer } = useBaseForm(state, onChanged)
  return (
    <>
      <form className="max-w-180 shrink-0" onSubmit={e => { e.preventDefault(); void submit() }}>
        <Panel title="Give your VPS an address" bodyClass="flex flex-col gap-4 p-4 text-mini text-text-secondary" footer={<Button type="submit" look="primary" disabled={isPending}>Use this domain</Button>}>{fields}</Panel>
      </form>
      {/* Not inside: its own form would send this one too. */}
      {question && <ConfirmModal confirmation={question} onClose={answer} />}
    </>
  )
}

const ABOUT: Record<Door['kind'], string> = {
  owner: 'The dashboard, for you alone. It opens only from the addresses below, and only in browsers that you approve on the page Devices.',
  dev: 'The dashboard for developers. Everybody can open its sign-in page, but only people that you add get in.',
}

function Doors({ state, isAtDoor, onChanged }: Props) {
  const { base, doors, secondStep } = state
  const [isNaming, setIsNaming] = useState(false)
  const [ownStep, setOwnStep] = useState<SecondStep | null>(null)
  const [confirmation, setConfirmation] = useState<Confirmation | null>(null)
  const { isPending, run } = useAction()
  const turn = async (kind: Door['kind'], isOn: boolean) => { await api(`/addresses/doors/${kind}`, 'PUT', { isOn }); await onChanged() }
  const change = ({ kind, name }: Door, isOn: boolean) => {
    if (isOn || kind !== 'owner' || !isAtDoor) return void run(() => turn(kind, isOn))
    setConfirmation({ title: `Turn off ${name}?`, button: 'Turn off', text: `You are using it right now, so the dashboard closes here. ${WAY_BACK}`, action: () => turn(kind, false) })
  }
  const remove = () => setConfirmation({
    title: `Remove the main domain ${base}?`, button: 'Remove', isDanger: true, typeName: base,
    text: `${doors.map(({ name }) => name).join(' and ')} stop working, and their records at Cloudflare are deleted. Instances with a name under ${base} that the VPS gave them are private again. After you choose another main domain, publish each of them again. Domains that you typed yourself stay. ${WAY_BACK}`,
    action: async () => { await api('/addresses/base', 'DELETE'); await onChanged() },
  })
  return (
    <Panel title={`Addresses under ${base}`} className="shrink-0" bodyClass="divide-y divide-line text-mini text-text-secondary" footer={<>
      <Button disabled={isPending} onClick={remove}>Remove</Button>
      <Button disabled={isPending} onClick={() => setIsNaming(true)}>Change names</Button>
    </>}>
      {doors.map(door => (
        <div key={door.kind} className="flex items-center justify-between gap-4 px-4 py-3">
          <div className="min-w-0">
            <p className="flex flex-wrap items-center gap-x-3 gap-y-1"><DoorLink name={door.name} /><DoorState door={door} /></p>
            <p className="mt-0.5 text-text-muted">{ABOUT[door.kind]}</p>
            {door.error && <p className="mt-0.5 text-danger wrap-anywhere">{door.error}</p>}
          </div>
          <Switch label={`${door.name} is open`} isOn={door.isOn} disabled={isPending} onChange={isOn => change(door, isOn)} />
        </div>
      ))}
      <div className="flex items-center justify-between gap-4 px-4 py-3">
        <div className="min-w-0">
          <p className="flex flex-wrap items-center gap-x-3 gap-y-1"><span className="text-small text-text">Authenticator app</span><Status tone={secondStep ? 'success' : 'warning'}>{secondStep ? 'Set up' : 'Not set up'}</Status></p>
          <p className="mt-0.5 text-text-muted">{secondStep ? 'Signing in over the internet asks for its code after your password.' : `${doorOf(doors, 'owner').name} opens only after you have set it up.`}</p>
        </div>
        {!isAtDoor && <Button look={secondStep ? 'secondary' : 'primary'} disabled={isPending} onClick={() => run(async () => setOwnStep(await api<SecondStep>('/second-step')))}>{secondStep ? 'Change' : 'Set up'}</Button>}
      </div>
      {isNaming && <NamesModal state={state} isAtDoor={isAtDoor} onChanged={onChanged} onClose={() => setIsNaming(false)} />}
      {ownStep && <SecondStepModal state={ownStep} isOwner onChanged={onChanged} onClose={() => setOwnStep(null)} />}
      {confirmation && <ConfirmModal confirmation={confirmation} onClose={() => setConfirmation(null)} />}
    </Panel>
  )
}

function NamesModal({ state, isAtDoor, onChanged, onClose }: Props & { onClose: () => void }) {
  const close = useWhileShown(onClose)
  const { fields, submit, isPending, question, answer } = useBaseForm(state, async () => { await onChanged(); close() })
  if (question) return <ConfirmModal confirmation={question} onClose={answer} />
  return (
    <Modal title="Change names" size="medium" submitLabel="Save" isPending={isPending} onSubmit={submit} onClose={onClose}>
      <p>The old names stop working. For another domain, first remove this one.{isAtDoor && ` You are using one of them right now, so the dashboard closes here. ${WAY_BACK}`}</p>
      {fields}
    </Modal>
  )
}

function Allowed({ state, onChanged }: { state: Addresses; onChanged: () => Promise<void> }) {
  const { allowed, doors, here } = state
  const { name } = doorOf(doors, 'owner')
  const [adding, setAdding] = useState<'here' | 'typed' | null>(null)
  const [confirmation, setConfirmation] = useState<Confirmation | null>(null)
  const isHereAllowed = allowed.some(({ isHere }) => isHere)
  const remove = ({ id, name: title, range, isCurrent }: AllowedAddress) => setConfirmation({
    title: `Remove ${title}?`, button: 'Remove', isDanger: isCurrent,
    text: isCurrent ? `You are using this address right now. You are signed out at once, and ${name} no longer opens on this network. ${WAY_BACK}`
      : `${name} no longer opens from ${range}, and whoever is signed in there is signed out at once.${allowed.length === 1 ? ` It is the last one, so ${name} then opens for nobody. ${WAY_BACK}` : ''}`,
    action: async () => { await api(`/addresses/allowed/${id}`, 'DELETE'); await onChanged() },
  })
  return (
    <Panel title={`Who can open ${name}`} className="shrink-0" bodyClass="text-mini text-text-secondary" footer={<>
      <Button onClick={() => setAdding('typed')}>Allow another address</Button>
      {here && !isHereAllowed && <Button look="primary" onClick={() => setAdding('here')}>Allow this network</Button>}
    </>}>
      <p className="px-4 py-3">{name} opens only from these addresses. To everybody else it shows nothing, not even the sign-in page. Everybody in such a network has the same address, so each browser there also needs your approval, once, on the page <a href="#devices" className="text-text underline underline-offset-2">Devices</a>. On connected devices, {LOCAL} always works.</p>
      {allowed.length === 0 ? <div className="px-4 pb-4"><Notice tone="warning">No address is allowed yet, so {name} opens for nobody.</Notice></div>
        : <ul aria-label="Allowed addresses" className="divide-y divide-line border-t border-line">
          {allowed.map(one => (
            <li key={one.id} className="flex items-center justify-between gap-4 px-4 py-2.5">
              <div className="min-w-0">
                <p className="flex flex-wrap items-center gap-x-3 gap-y-1"><span className="text-text wrap-anywhere">{one.name}</span>
                  {one.isCurrent ? <Status tone="info">You are here</Status> : one.isHere && <Status tone="neutral">Network of the VPS</Status>}</p>
                <p className="text-micro text-text-muted wrap-anywhere">{one.range} · {one.lastUsed ? `last used ${dateTime(one.lastUsed)}` : 'never used'}</p>
              </div>
              <Button aria-label={`Remove ${one.name}`} onClick={() => remove(one)}>Remove</Button>
            </li>
          ))}
        </ul>}
      {adding && <AllowModal state={state} isTyped={adding === 'typed'} onChanged={onChanged} onClose={() => setAdding(null)} />}
      {confirmation && <ConfirmModal confirmation={confirmation} onClose={() => setConfirmation(null)} />}
    </Panel>
  )
}

function AllowModal({ state, isTyped, onChanged, onClose }: { state: Addresses; isTyped: boolean; onChanged: () => Promise<void>; onClose: () => void }) {
  const { fields, submit } = useAllowForm(state, isTyped, onChanged)
  const { isPending, run } = useAction()
  const close = useWhileShown(onClose)
  return (
    <Modal title={isTyped ? 'Allow another address' : 'Allow this network'} submitLabel="Allow" isPending={isPending} onSubmit={async () => { if (await run(submit)) close() }} onClose={onClose}>{fields}</Modal>
  )
}
