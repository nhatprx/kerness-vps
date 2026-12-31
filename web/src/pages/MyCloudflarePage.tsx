import { useEffect, useState } from 'react'
import { placeBefore } from '../app/routes.ts'
import { api, dateTime, usePoll } from '../lib.ts'
import type { MyCloudflare } from '../types.ts'
import { Button, buttonClass } from '../ui/Button.tsx'
import { LabelledField } from '../ui/LabelledField.tsx'
import { Modal } from '../ui/Modal.tsx'
import { Loading, Notice } from '../ui/Notice.tsx'
import { Facts, Panel } from '../ui/Panel.tsx'
import { Status } from '../ui/Status.tsx'
import { Step } from '../ui/Step.tsx'
import { Table } from '../ui/Table.tsx'
import { useToast } from '../ui/toast.tsx'
import { useAction, useWhileShown } from '../ui/useAction.ts'
import { DomainLink } from './DomainParts.tsx'
import { OwnState } from './OwnDomains.tsx'

/** The page Cloudflare of a developer: their own account, for names of their own projects. */
export function MyCloudflarePage() {
  const { data, error, reload } = usePoll<MyCloudflare>('/my/cloudflare', 5000)
  const [isChanging, setIsChanging] = useState(false)
  const [isDisconnecting, setIsDisconnecting] = useState(false)
  /** What disconnecting could not remove. */
  const [left, setLeft] = useState('')
  const toast = useToast()
  // Who goes to another page has given up connecting, and must not be sent back from here some time later.
  useEffect(() => () => { placeBefore() }, [])
  if (!data) return <Loading error={error} />
  const onConnected = async ({ zones }: MyCloudflare) => {
    toast('Cloudflare is connected')
    const place = zones.length > 0 ? placeBefore() : null
    if (place) { location.hash = place; return }
    setLeft('')
    setIsChanging(false)
    await reload()
  }
  const { isConnected, domains, leaving, zones } = data
  return (
    <>
      {error && <Notice tone="danger">{error}</Notice>}
      {left && <Notice tone="warning">Cloudflare is disconnected. {left}</Notice>}
      {data.error && <Notice tone="warning">{data.error}</Notice>}
      {isConnected && leaving.length > 0 && <Notice tone="info">These records still have to be removed at Cloudflare. The VPS keeps trying: {leaving.join(', ')}</Notice>}
      {!isConnected || isChanging
        ? <ConnectPanel state={data} onConnected={onConnected} {...(isConnected && { onCancel: () => setIsChanging(false) })} />
        : <Panel title="Your Cloudflare account" className="shrink-0" actions={<Status tone={data.error ? 'warning' : 'success'}>{data.error ? 'Needs attention' : 'Connected'}</Status>}
          footer={<>
            <Button onClick={() => setIsDisconnecting(true)}>Disconnect</Button>
            <Button look={data.error ? 'primary' : 'secondary'} onClick={() => setIsChanging(true)}>Use another token</Button>
          </>}>
          <Facts facts={[
            ['Account', [...new Set(zones.map(({ account }) => account))].join(', ') || 'Known after you add a domain there'],
            ['Connected', dateTime(data.since)],
            ['Domains', 'Give them to an instance under Instances, in its menu, with Domains'],
          ]} />
        </Panel>}
      {isConnected && zones.length === 0 && <Notice tone="info">Your token cannot see any domain. Add one at Cloudflare, or use a token for the right one.</Notice>}
      {domains.length > 0 && <Table label="Names of your instances" items={domains} idOf={({ name }) => name} isPaged={domains.length > 25} empty={null}
        columns={[
          { name: 'Name', show: domain => <DomainLink domain={domain} /> },
          { name: 'Leads to', width: 'w-2/5', show: ({ project, port, error }) => <>{project}, port {port}{error && <span className="block text-micro text-warning wrap-anywhere">{error}</span>}</> },
          { name: 'State', width: 'w-1/5', show: domain => <OwnState state={domain.state} /> },
        ]} />}
      {isConnected && zones.length > 0 && <Table label="Domains at Cloudflare" items={zones} idOf={({ name }) => name} isPaged={zones.length > 25} empty={null}
        columns={[
          { name: 'Domain at Cloudflare', show: ({ name }) => name },
          { name: 'Account', width: 'w-2/5', show: ({ account }) => account || '–' },
          { name: 'State', width: 'w-1/5', show: ({ status }) => <Status tone={status === 'active' ? 'success' : 'warning'}>{status === 'active' ? 'Active' : `Not active: ${status}`}</Status> },
        ]} />}
      {isDisconnecting && <DisconnectModal names={domains.map(({ name }) => name)} onClose={() => setIsDisconnecting(false)}
        onDone={async rest => { setLeft(rest); if (!rest) toast('Cloudflare is disconnected'); await reload() }} />}
    </>
  )
}

/** What each right is for. The same ones as for the account of the owner, see CloudflareConnect.tsx. */
const RIGHTS: [string, string][] = [
  ['Zone: Read', 'Find your domains'],
  ['DNS: Edit', 'Make names lead to your instances, and remove them again'],
  ['Cloudflare Tunnel: Edit', 'Bring visitors to your instances. Each instance gets a tunnel of its own'],
]

interface ConnectProps { state: MyCloudflare; onConnected: (state: MyCloudflare) => Promise<void>; onCancel?: () => void }

function ConnectPanel({ state: { tokenPage, userTokenPage }, onConnected, onCancel }: ConnectProps) {
  const [token, setToken] = useState('')
  const { isPending, run } = useAction()
  const save = () => run(async () => onConnected(await api<MyCloudflare>('/my/cloudflare', 'POST', { token: token.trim() })))
  return (
    <form className="max-w-180 shrink-0" onSubmit={e => { e.preventDefault(); void save() }}>
      <Panel title="Connect your Cloudflare account" bodyClass="flex flex-col gap-5 p-4 text-mini text-text-secondary"
        footer={<>{onCancel && <Button disabled={isPending} onClick={onCancel}>Cancel</Button>}<Button type="submit" look="primary" disabled={isPending} className="min-w-20">Connect</Button></>}>
        <p>This is optional. With your own account, you give your instances any names in your own domains, without asking the owner of the VPS.</p>
        <Facts facts={RIGHTS} />
        <Notice tone="info">The token stays on this VPS, and the dashboard shows it to nobody. But whoever owns the VPS could read it from the disk. So make a token only for this, for a single domain, and delete it at Cloudflare when you leave.</Notice>
        <ol className="flex flex-col gap-5">
          <Step number={1}>
            <p>Open the page for a new API token. The rights are filled in already. Check that all three are there.</p>
            <a className={`mt-2 ${buttonClass()}`} href={userTokenPage} target="_blank" rel="noreferrer">Open the page at Cloudflare</a>
            <p className="mt-1.5 text-micro text-text-muted">For an account that belongs to a team, <a href={tokenPage} target="_blank" rel="noreferrer" className="underline underline-offset-2">make a token of the account</a>.</p>
          </Step>
          <Step number={2}><p>Under <span className="text-text">Zone Resources</span>, choose <span className="text-text">Specific zone</span> and your domain. The right for tunnels is always for the whole account.</p></Step>
          <Step number={3}><p>Create the token, and copy it. Cloudflare shows it only once.</p></Step>
          <Step number={4}><LabelledField label="API token" type="password" required autoComplete="off" hint="Nobody can see it here again." value={token} onChange={e => setToken(e.target.value)} /></Step>
        </ol>
      </Panel>
    </form>
  )
}

function DisconnectModal({ names, onDone, onClose }: { names: string[]; onDone: (left: string) => Promise<void>; onClose: () => void }) {
  const [typed, setTyped] = useState('')
  const { isPending, run } = useAction()
  const close = useWhileShown(onClose)
  const hasNames = names.length > 0
  const disconnect = () => run(async () => {
    const { left } = await api<{ left: string }>('/my/cloudflare', 'DELETE', { removeDomains: hasNames })
    await onDone(left)
    close()
  })
  return (
    <Modal title="Disconnect Cloudflare?" submitLabel="Disconnect" isDanger={hasNames} isPending={isPending || (hasNames && typed !== 'disconnect')} onSubmit={disconnect} onClose={onClose}>
      <p>The VPS removes what it made in your account, and forgets your token. The token itself stays at Cloudflare until you delete it there.</p>
      {hasNames && <>
        <p>These names stop working right away:</p>
        <ul aria-label="Names that stop working" className="max-h-40 overflow-y-auto rounded-frame border border-line px-3 py-2 text-text">{names.map(name => <li key={name} className="wrap-anywhere">{name}</li>)}</ul>
        <LabelledField label={'Type "disconnect" to confirm'} autoComplete="off" autoCapitalize="none" spellCheck={false} value={typed} onChange={e => setTyped(e.target.value)} />
      </>}
    </Modal>
  )
}
