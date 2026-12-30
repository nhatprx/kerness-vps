import { useEffect, useState, type ReactNode } from 'react'
import { api } from '../lib.ts'
import type { CloudflareState } from '../types.ts'
import { Button, buttonClass } from '../ui/Button.tsx'
import { LabelledField } from '../ui/LabelledField.tsx'
import { Modal } from '../ui/Modal.tsx'
import { Facts, Panel } from '../ui/Panel.tsx'
import { Step } from '../ui/Step.tsx'
import { useAction, useWhileShown } from '../ui/useAction.ts'

/** The only address that Cloudflare sends a browser back to. */
const RETURN_HOST = 'localhost:8787'
const RETURN_TO = `http://${RETURN_HOST}/cloudflare`
const CLIENTS_PAGE = 'https://dash.cloudflare.com/?to=/:account/oauth-clients'

type Way = 'sign-in' | 'token' | { url: string }
interface Props { state: CloudflareState; onConnected: (state: CloudflareState) => Promise<void>; onChanged: () => Promise<void>; onCancel?: () => void; cancelName?: string }

/** What Cloudflare sent the browser back with, once. It must not stay in the address, where it would be sent again. */
function takeAnswer(): string | null {
  const answer = /^#cloudflare\/return\?(.+)$/.exec(location.hash)?.[1]
  if (!answer) return null
  history.replaceState(null, '', '#cloudflare')
  return `${RETURN_TO}?${answer}`
}

/** Finishes the sign-in when Cloudflare has just sent the owner back. `failure` is why that did not connect. */
export function useReturn(onConnected: (state: CloudflareState) => Promise<void>) {
  const [isFinishing, setIsFinishing] = useState(false)
  const [failure, setFailure] = useState('')
  useEffect(() => {
    const answer = takeAnswer()
    if (!answer) return
    setIsFinishing(true)
    api<CloudflareState>('/cloudflare/finish', 'POST', { address: answer })
      .then(onConnected, (e: Error) => { setFailure(e.message) }).finally(() => setIsFinishing(false))
  }, [])
  return { isFinishing, failure, setFailure }
}

/** All ways to connect: signing in at Cloudflare, here or by pasting the address of the last page, and an API token. */
export function ConnectPanel({ state, onConnected, onChanged, onCancel, cancelName = 'Cancel' }: Props) {
  const { canSignIn, ownClient, tokenPage, userTokenPage } = state
  const [chosen, setChosen] = useState<Way | null>(null)
  const [isChangingClient, setIsChangingClient] = useState(false)
  const [address, setAddress] = useState('')
  const [token, setToken] = useState('')
  const { isPending, run } = useAction()
  const way = chosen ?? (canSignIn ? 'sign-in' : 'token')
  const canReturn = location.host === RETURN_HOST

  const signIn = () => run(async () => {
    const { url, returns } = await api<{ url: string; returns: boolean }>('/cloudflare/sign-in', 'POST')
    // Shown as a link instead of opened here: phones block a window that opens only after an answer.
    if (returns) location.assign(url)
    else { setAddress(''); setChosen({ url }) }
  })
  const finish = () => run(async () => onConnected(await api<CloudflareState>('/cloudflare/finish', 'POST', { address: address.trim() })))
  const saveToken = () => run(async () => onConnected(await api<CloudflareState>('/cloudflare/token', 'POST', { token: token.trim() })))

  const client = <Button disabled={isPending} onClick={() => setIsChangingClient(true)}>{ownClient ? 'Change OAuth client' : 'Use your own OAuth client'}</Button>
  const cancel = onCancel && <Button disabled={isPending} onClick={onCancel}>{cancelName}</Button>
  const back = canSignIn && <Button disabled={isPending} onClick={() => setChosen(null)}>Back</Button>
  const submit = <Button type="submit" look="primary" disabled={isPending} className="min-w-20">Connect</Button>
  return (
    <>
      {way === 'sign-in' && <Ways footer={<>
        {cancel}{client}
        <Button disabled={isPending} onClick={() => setChosen('token')}>Use an API token instead</Button>
        <Button look="primary" disabled={isPending} onClick={signIn}>{canReturn ? 'Connect with Cloudflare' : 'Connect here anyway'}</Button>
      </>}>
        <About />
        {!canReturn && <p className="text-text">This is easiest on a computer with vps-connect, at http://{RETURN_HOST}. Here you have to copy an address at the end.</p>}
      </Ways>}

      {way === 'token' && <Ways onSubmit={saveToken} footer={<>{cancel}{!canSignIn && client}{back}{submit}</>}>
        <About />
        <ol className="flex flex-col gap-5">
          <Step number={1}>
            <p>Open the page for a new API token. The rights are filled in already. Check that all three are there, because Cloudflare can leave one out.</p>
            <a className={`mt-2 ${buttonClass()}`} href={tokenPage} target="_blank" rel="noreferrer">Open the page at Cloudflare</a>
            <p className="mt-1.5 text-micro text-text-muted">If Cloudflare says that you may not do this, <a href={userTokenPage} target="_blank" rel="noreferrer" className="underline underline-offset-2">make a token for your own user</a>.</p>
          </Step>
          <Step number={2}><p>Create the token, and copy it. Cloudflare shows it only once.</p></Step>
          <Step number={3}>
            <LabelledField label="API token" type="password" required autoComplete="off" hint="It stays on the VPS, and nobody can see it here again." value={token} onChange={e => setToken(e.target.value)} />
          </Step>
        </ol>
      </Ways>}

      {typeof way === 'object' && <Ways onSubmit={finish} footer={<>
        {back}<Button disabled={isPending} onClick={signIn}>Start again</Button>{submit}
      </>}>
        <ol className="flex flex-col gap-5">
          <Step number={1}>
            <p>Sign in at Cloudflare, choose your account, and press Authorize. You have 10 minutes.</p>
            <a className={`mt-2 ${buttonClass()}`} href={way.url} target="_blank" rel="noreferrer">Open Cloudflare</a>
          </Step>
          <Step number={2}><p>The last page does not load. This is right: it is an address of a computer with vps-connect. Copy the whole address of that page.</p></Step>
          <Step number={3}>
            <LabelledField label="Address of the last page" required autoComplete="off" autoCapitalize="none" spellCheck={false} placeholder={`${RETURN_TO}?code=…`} value={address} onChange={e => setAddress(e.target.value)} />
          </Step>
        </ol>
      </Ways>}

      {isChangingClient && <ClientModal current={ownClient} onSaved={async () => { setChosen(null); await onChanged() }} onClose={() => setIsChangingClient(false)} />}
    </>
  )
}

function Ways({ onSubmit, footer, children }: { onSubmit?: () => void; footer: ReactNode; children: ReactNode }) {
  return (
    <form className="max-w-180 shrink-0" onSubmit={e => { e.preventDefault(); onSubmit?.() }}>
      <Panel title="Connect Cloudflare" bodyClass="flex flex-col gap-5 p-4 text-mini text-text-secondary" footer={footer}>{children}</Panel>
    </form>
  )
}

/** Every right with its reason. `scopes` in internal/cloudflare/oauth.go asks for the same ones. */
const RIGHTS: [string, string][] = [
  ['Zone: Read', 'Find your domains, and the account they are in'],
  ['DNS: Edit', 'Make names lead to your VPS, and remove them again'],
  ['Cloudflare Tunnel: Edit', 'Bring visitors to your apps without an open port at home'],
]

const About = () => (
  <>
    <p>The VPS uses your Cloudflare account for the domains of projects, sites and Storage, and for Auto-update IP. You connect it once for all of them.</p>
    <Facts facts={RIGHTS} />
    <p>VPS Control asks for exactly these rights. It cannot pay, change members, or delete your domains. You can take the rights away here or at Cloudflare at any time.</p>
  </>
)

/** What Cloudflare asks for when the owner makes a client. */
const CLIENT_FACTS: [string, string][] = [
  ['Client name', 'VPS Control'],
  ['Response type', 'Code'],
  ['Grant type', 'Authorization Code and Refresh Token'],
  ['Token authentication method', 'None (PKCE)'],
  ['Redirect URL', RETURN_TO],
  ['Scopes', 'Zone Read, DNS Read, DNS Write, Cloudflare Tunnel Read, Cloudflare Tunnel Write. The last two can be listed as Argo Tunnel'],
]

function ClientModal({ current, onSaved, onClose }: { current: string; onSaved: () => Promise<void>; onClose: () => void }) {
  const [id, setId] = useState(current)
  const { isPending, run } = useAction()
  const close = useWhileShown(onClose)
  const save = () => run(async () => { await api('/cloudflare/client', 'PUT', { id: id.trim() }); await onSaved(); close() })
  return (
    <Modal title="Your own OAuth client" size="medium" submitLabel="Save" isPending={isPending} onSubmit={save} onClose={onClose}>
      <p>With an OAuth client, you connect with one click instead of an API token. Make it once in your Cloudflare account, on the page <a href={CLIENTS_PAGE} target="_blank" rel="noreferrer" className="underline underline-offset-2">OAuth clients</a>, with these values. It can stay private.</p>
      <Facts facts={CLIENT_FACTS} />
      <LabelledField label="Client ID" hint={current ? 'Leave empty to stop using it.' : 'Cloudflare shows it after you have created the client. It is not a secret.'} required={!current}
        autoComplete="off" autoCapitalize="none" spellCheck={false} value={id} onChange={e => setId(e.target.value)} />
    </Modal>
  )
}
