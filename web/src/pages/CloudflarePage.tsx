import { useEffect, useState, type ReactNode } from 'react'
import { placeBefore } from '../app/routes.ts'
import { api, dateTime, usePoll } from '../lib.ts'
import type { Addresses, CloudflareState, Domain, DomainState, DynDNS } from '../types.ts'
import { Button } from '../ui/Button.tsx'
import { LabelledField, LabelledSelect } from '../ui/LabelledField.tsx'
import { Modal } from '../ui/Modal.tsx'
import { Loading, Notice } from '../ui/Notice.tsx'
import { Facts, Panel } from '../ui/Panel.tsx'
import { Status } from '../ui/Status.tsx'
import { Table } from '../ui/Table.tsx'
import { useToast } from '../ui/toast.tsx'
import { useAction, useWhileShown } from '../ui/useAction.ts'
import { AddressPanels } from './AddressPanels.tsx'
import { ConnectPanel, useReturn } from './CloudflareConnect.tsx'
import { DomainLink, isComing } from './DomainParts.tsx'

const NEW_DOMAIN_PAGE = 'https://dash.cloudflare.com/?to=/:account/add-site'

/** `isAtDoor`: the owner is here over the internet. */
export function CloudflarePage({ isAtDoor = false }: { isAtDoor?: boolean }) {
  const { data, error, reload } = usePoll<CloudflareState>('/cloudflare', 5000)
  const { data: web, error: webError, reload: reloadWeb } = usePoll<DomainState>('/domains', 5000)
  const { data: address, reload: reloadAddress } = usePoll<DynDNS>('/dyndns', 5000)
  const { data: own, error: ownError, reload: reloadOwn } = usePoll<Addresses>('/addresses', 5000)
  /** What disconnecting could not remove. */
  const [left, setLeft] = useState('')
  const [isChanging, setIsChanging] = useState(false)
  const [isDisconnecting, setIsDisconnecting] = useState(false)
  const { isPending, run } = useAction()
  const toast = useToast()
  const reloadAll = async () => { await Promise.all([reload(), reloadWeb(), reloadAddress(), reloadOwn()]) }

  const onConnected = async ({ zones }: CloudflareState) => {
    toast('Cloudflare is connected')
    // Without a domain, the page has something to say first.
    const place = zones.length > 0 ? placeBefore() : null
    if (place) { location.hash = place; return }
    await reloadAll()
    setFailure('')
    setLeft('')
    setIsChanging(false)
  }
  const { isFinishing, failure, setFailure } = useReturn(onConnected)
  // Who goes to another page has given up connecting, and must not be sent back from here some time later.
  useEffect(() => () => { placeBefore() }, [])

  if (isFinishing) return <p role="status" className="text-mini text-text-muted">Connecting with Cloudflare…</p>
  if (!data) return <Loading error={error} />

  const domains = web?.domains ?? []
  const isConnected = data.kind !== ''
  const repair = () => run(async () => { await api('/cloudflare/repair', 'POST'); await reloadWeb() }, 'The domains are being repaired. This can take a minute.')
  const names: Name[] = [
    ...domains.map(domain => ({ name: domain.name, show: <DomainLink domain={domain} />, leadsTo: targetOf(domain),
      state: !isConnected ? <Status tone="warning">Waiting for Cloudflare</Status> : isComing(domain.progress) ? <Status tone={domain.progress?.state === 'late' ? 'warning' : 'info'}>{domain.progress?.state === 'late' ? 'Not working yet' : 'Creating…'}</Status> : <Status tone={web?.connected ? 'success' : 'info'}>{web?.connected ? 'Connected' : 'Connecting…'}</Status> })),
    ...(address?.name ? [{ name: address.name, show: address.name, leadsTo: `Your home, by Auto-update IP${address.ip ? `, ${address.ip}` : ''}`,
      state: address.error ? <Status tone="warning">Not working</Status> : <Status tone={address.ip ? 'success' : 'info'}>{address.ip ? 'Up to date' : 'Checking…'}</Status> }] : []),
  ]
  return (
    <>
      {error && <Notice tone="danger">{error}</Notice>}
      {failure && <Notice tone="danger">{failure}</Notice>}
      {left && <Notice tone="warning">Cloudflare is disconnected. <WithLinks text={left} /></Notice>}
      {data.error && <Notice tone="warning">{data.error}</Notice>}
      {(webError ?? web?.error) && <Notice tone="warning">Domains: {webError ?? web?.error}</Notice>}
      {ownError && <Notice tone="warning">Addresses of the VPS: {ownError}</Notice>}
      {address?.error && <Notice tone="warning">Auto-update IP: {address.error}</Notice>}
      {!isConnected && domains.length > 0 && <Notice tone="info">The domains below need Cloudflare. They come back by themselves after you connect.</Notice>}

      {!isConnected && web && address && names.length === 0 && <p className="max-w-180 shrink-0 text-mini text-text-secondary">This is optional. Without Cloudflare and a domain, everything works on your connected devices, but nobody else can open your projects and sites.</p>}
      {!isConnected || isChanging
        ? <ConnectPanel key={data.kind} state={data} onConnected={onConnected} onChanged={reload} {...(isConnected && { onCancel: () => setIsChanging(false) })} />
        : <Panel title="Connection" className="shrink-0" actions={<Status tone={data.error ? 'warning' : 'success'}>{data.error ? 'Needs attention' : 'Connected'}</Status>}
          footer={<>
            <Button disabled={isPending} onClick={() => setIsDisconnecting(true)}>Disconnect</Button>
            {domains.length > 0 && <Button disabled={isPending} onClick={repair}>Repair</Button>}
            <Button look={data.error ? 'primary' : 'secondary'} disabled={isPending} onClick={() => setIsChanging(true)}>Connect again</Button>
          </>}>
          <Facts facts={[
            ['Account', [...new Set(data.zones.map(({ account }) => account))].join(', ') || 'Known after you add a domain there'],
            ['Connected', dateTime(data.since)],
            ['With', data.kind === 'oauth' ? 'Sign-in at Cloudflare. The VPS renews it by itself.' : 'API token'],
            ...(domains.length > 0 ? [['Repair', 'Puts the tunnel and the records at Cloudflare back as this VPS needs them. It does not change records that Kerness did not make.'] as [string, string]] : []),
          ]} />
        </Panel>}
      {isConnected && data.zones.length === 0 && <Notice tone="info">
        There is no domain in this Cloudflare account yet. <a href={NEW_DOMAIN_PAGE} target="_blank" rel="noreferrer" className="underline underline-offset-2">Add a domain at Cloudflare first</a>. It shows up here within a day, or when you connect again.
      </Notice>}

      {own && (own.base ? <AddressPanels state={own} isAtDoor={isAtDoor} onChanged={reloadAll} /> : isConnected && !isChanging && data.zones.length > 0 && <AddressPanels state={own} isAtDoor={isAtDoor} onChanged={reloadAll} />)}

      {(isConnected || names.length > 0) && <Table label="Names in use" items={names} idOf={({ name }) => name} isPaged={names.length > 25}
        empty="No name leads to this VPS yet. You add names at Projects, Sites, Storage and Devices."
        columns={[
          { name: 'Name in use', show: ({ show }) => show },
          { name: 'Leads to', width: 'w-2/5', show: ({ leadsTo }) => leadsTo },
          { name: 'State', width: 'w-1/5', show: ({ state }) => state },
        ]} />}
      {data.zones.length > 0 && <Table label="Domains at Cloudflare" items={data.zones} idOf={({ name }) => name} isPaged={data.zones.length > 25} empty={null}
        columns={[
          { name: 'Domain at Cloudflare', show: ({ name }) => name },
          { name: 'Account', width: 'w-2/5', show: ({ account }) => account || '–' },
          { name: 'State', width: 'w-1/5', show: ({ status }) => <Status tone={status === 'active' ? 'success' : 'warning'}>{status === 'active' ? 'Active' : `Not active: ${status}`}</Status> },
        ]} />}
      {isDisconnecting && <DisconnectModal domains={domains} address={address?.name ?? ''} onClose={() => setIsDisconnecting(false)}
        onDone={async rest => { setLeft(rest); setFailure(''); setIsChanging(false); if (!rest) toast('Cloudflare is disconnected'); await reloadAll() }} />}
    </>
  )
}

interface Name { name: string; show: ReactNode; leadsTo: string; state: ReactNode }

const targetOf = ({ project, port, site, storage, pool, door }: Domain) =>
  door ? `The dashboard, for ${door === 'owner' ? 'you' : 'developers'}` : site ? `Site ${site}` : storage ? 'Storage' : pool ? 'Agent Pool' : `Project ${project}, port ${port}`

/** Makes links of the addresses at Cloudflare in a text of the server. */
const WithLinks = ({ text }: { text: string }) => text.split(/(https:\/\/dash\.cloudflare\.com\/(?:[^\s,]*[^\s,.])?)/).map((part, i) =>
  i % 2 ? <a key={i} href={part} target="_blank" rel="noreferrer" className="underline underline-offset-2">{part}</a> : part)

interface DisconnectProps { domains: Domain[]; address: string; onDone: (left: string) => Promise<void>; onClose: () => void }

function DisconnectModal({ domains, address, onDone, onClose }: DisconnectProps) {
  const [typed, setTyped] = useState('')
  const [record, setRecord] = useState('keep')
  const { isPending, run } = useAction()
  const close = useWhileShown(onClose)
  const hasDomains = domains.length > 0
  const disconnect = () => run(async () => {
    const { left } = await api<{ left: string }>('/cloudflare/disconnect', 'POST', { removeDomains: hasDomains, removeAddress: !!address && record === 'delete' })
    await onDone(left)
    close()
  })
  return (
    <Modal title="Disconnect Cloudflare?" submitLabel="Disconnect" isDanger={hasDomains} isPending={isPending || (hasDomains && typed !== 'disconnect')} onSubmit={disconnect} onClose={onClose}>
      <p>The VPS removes its tunnel at Cloudflare and forgets the connection.</p>
      {hasDomains && <>
        <p>These names stop working right away, and their records at Cloudflare are deleted:</p>
        <ul aria-label="Names that stop working" className="max-h-40 overflow-y-auto rounded-frame border border-line px-3 py-2 text-text">{domains.map(({ name }) => <li key={name} className="wrap-anywhere">{name}</li>)}</ul>
      </>}
      {address && <>
        <p>Auto-update IP is turned off. When the IP of your home changes, devices away from home can no longer find the VPS at {address}.</p>
        <LabelledSelect label={`The record ${address}`} value={record} onChange={setRecord} options={[
          { value: 'keep', name: 'Keep it with the IP of today' },
          { value: 'delete', name: 'Delete it too' },
        ]} />
      </>}
      {hasDomains && <LabelledField label={'Type "disconnect" to confirm'} autoComplete="off" autoCapitalize="none" spellCheck={false} value={typed} onChange={e => setTyped(e.target.value)} />}
    </Modal>
  )
}
