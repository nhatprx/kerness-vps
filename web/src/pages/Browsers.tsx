import { useState } from 'react'
import { api, dateTime, time, usePoll } from '../lib.ts'
import type { Addresses, ApprovedBrowser, BrowserList, WaitingBrowser } from '../types.ts'
import { Button } from '../ui/Button.tsx'
import { Checkbox } from '../ui/Checkbox.tsx'
import { ConfirmModal, type Confirmation } from '../ui/ConfirmModal.tsx'
import { LabelledField } from '../ui/LabelledField.tsx'
import { Modal } from '../ui/Modal.tsx'
import { Notice } from '../ui/Notice.tsx'
import { Panel } from '../ui/Panel.tsx'
import { Status } from '../ui/Status.tsx'
import { useAction, useWhileShown } from '../ui/useAction.ts'
import { doorOf, LOCAL } from './AddressParts.tsx'

/** The browsers that the owner has approved at their address on the internet, and those that ask for it right now. */
export function useBrowsers() {
  // Somebody stands in front of the other device and waits for this.
  const { data, error, reload } = usePoll<BrowserList>('/browsers', 4_000)
  const { data: addresses } = usePoll<Addresses>('/addresses', 60_000)
  const door = addresses?.base ? doorOf(addresses.doors, 'owner') : undefined
  const isShown = !!error || !!door?.isOn || (!!data && data.approved.length + data.waiting.length > 0)
  return { data, error, reload, name: door?.name || 'your address on the internet', isShown }
}
type Browsers = ReturnType<typeof useBrowsers>

/** At the top of the page, because this is what the owner has come for. */
export function WaitingBrowsers({ browsers: { data, reload, name } }: { browsers: Browsers }) {
  const [approving, setApproving] = useState<WaitingBrowser | null>(null)
  const { isPending, run } = useAction()
  const refuse = (id: string) => run(async () => { try { await api(`/browsers/requests/${id}`, 'DELETE') } finally { await reload() } })
  return (
    <>
      {data && data.waiting.length > 0 && <Panel title="Waiting for your approval" className="shrink-0 border-warning-line" bodyClass="text-mini text-text-secondary">
        <p className="px-4 py-3">These browsers want to open {name}. Approve one only if you are opening it yourself right now and it shows the same code. Refuse the others.</p>
        <ul aria-label="Waiting browsers" className="divide-y divide-line border-t border-line">
          {data.waiting.map(one => (
            <li key={one.id} className="flex flex-wrap items-center justify-between gap-x-4 gap-y-2 px-4 py-2.5">
              <div className="min-w-0">
                <p className="flex flex-wrap items-center gap-x-3"><span className="font-mono text-regular text-text">{one.code}</span><span className="text-text">{one.kind}</span></p>
                <p className="text-micro text-text-muted wrap-anywhere">{one.address} · asked at {time(one.at)}, ends at {time(one.until)}</p>
              </div>
              <div className="flex gap-2">
                <Button aria-label={`Refuse ${one.code}`} disabled={isPending} onClick={() => refuse(one.id)}>Refuse</Button>
                <Button look="primary" aria-label={`Approve ${one.code}`} disabled={isPending} onClick={() => setApproving(one)}>Approve</Button>
              </div>
            </li>
          ))}
        </ul>
      </Panel>}
      {approving && <ApproveModal browser={approving} onEnd={reload} onClose={() => setApproving(null)} />}
    </>
  )
}

function ApproveModal({ browser: { id, code, kind, address, at }, onEnd, onClose }: { browser: WaitingBrowser; onEnd: () => Promise<void>; onClose: () => void }) {
  const [name, setName] = useState(kind)
  const [isSame, setIsSame] = useState(false)
  const { isPending, run } = useAction()
  const close = useWhileShown(onClose)
  const approve = async () => { if (await run(() => api(`/browsers/requests/${id}`, 'POST', { code, name }), `Approved ${name}`)) close(); await onEnd() }
  return (
    <Modal title="Approve this browser?" submitLabel="Approve" isPending={isPending || !isSame} onSubmit={approve} onClose={onClose}>
      <p>Look at the other device. It has to show this code now:</p>
      <p className="rounded-control border border-line bg-control px-3 py-2 text-center font-mono text-display text-text select-all">{code}</p>
      <p>{kind} at <span className="wrap-anywhere">{address}</span>, asked at {time(at)}.</p>
      <Checkbox isChecked={isSame} onChange={setIsSame}>The other device is in front of me and shows this code</Checkbox>
      <LabelledField label="Name" hint="How you find it in the list later." required maxLength={40} autoComplete="off" value={name} onChange={e => setName(e.target.value)} />
    </Modal>
  )
}

export function ApprovedBrowsers({ browsers: { data, error, reload, name } }: { browsers: Browsers }) {
  const [confirmation, setConfirmation] = useState<Confirmation | null>(null)
  const [place, setPlace] = useState<{ word: string; until: number } | null>(null)
  const { isPending, run } = useAction()
  const remove = ({ id, name: title, isCurrent }: ApprovedBrowser) => setConfirmation({
    title: `Remove ${title}?`, button: 'Remove', isDanger: isCurrent,
    text: isCurrent ? `You are using this browser right now. You are signed out at once, and have to approve it again from another device. ${LOCAL} keeps working on your connected devices.`
      : `It is signed out at once, and what is open in it closes. To open ${name} in it again, you have to approve it again.`,
    action: async () => { await api(`/browsers/${id}`, 'DELETE'); await reload() },
  })
  return (
    <Panel title="Browsers without a key file" className="shrink-0" bodyClass="text-mini text-text-secondary">
      <p className="px-4 py-3">{name} opens only in these browsers, and only from the networks that you allow on the page <a href="#cloudflare" className="text-text underline underline-offset-2">Cloudflare</a>. To add one, open {name} in it: it shows a code, and you approve it here. A browser keeps this in its data. After you delete that data, or in a private window, you have to approve it again.</p>
      <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-2 border-t border-line px-4 py-2.5">
        {place ? <p role="status">Type <span className="font-mono text-regular text-text select-all">{place.word}</span> on the other device. It opens one place until {time(place.until)}, and the browser still needs your approval.</p>
          : <p>Does the other device say that too many are waiting? Reserve a place for it.</p>}
        <Button disabled={isPending} onClick={() => run(async () => setPlace(await api('/browsers/place', 'POST')))}>{place ? 'Another word' : 'Reserve a place'}</Button>
      </div>
      {error && <div className="px-4 pb-4"><Notice tone="danger">{error}</Notice></div>}
      {data && (data.approved.length === 0 ? <p className="border-t border-line px-4 py-6 text-center text-text-muted">No browser is approved yet.</p>
        : <ul aria-label="Approved browsers" className="divide-y divide-line border-t border-line">
          {data.approved.map(one => (
            <li key={one.id} className="flex items-center justify-between gap-4 px-4 py-2.5">
              <div className="min-w-0">
                <p className="flex flex-wrap items-center gap-x-3 gap-y-1"><span className="text-text wrap-anywhere">{one.name}</span>{one.isCurrent && <Status tone="info">This browser</Status>}</p>
                <p className="text-micro text-text-muted wrap-anywhere">{one.name === one.kind ? '' : `${one.kind} · `}last seen {dateTime(one.lastSeen)} from {one.lastAddress} · approved {dateTime(one.approved)}</p>
              </div>
              <Button aria-label={`Remove ${one.name}`} onClick={() => remove(one)}>Remove</Button>
            </li>
          ))}
        </ul>)}
      {confirmation && <ConfirmModal confirmation={confirmation} onClose={() => setConfirmation(null)} />}
    </Panel>
  )
}
