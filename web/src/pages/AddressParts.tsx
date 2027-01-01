import { useState, type ReactNode } from 'react'
import { api, ApiError } from '../lib.ts'
import type { Addresses, Door } from '../types.ts'
import { Button } from '../ui/Button.tsx'
import { LabelledField } from '../ui/LabelledField.tsx'
import { Status, type Tone } from '../ui/Status.tsx'
import { hostOf, useSetDomain } from './DomainParts.tsx'

// The own addresses of the VPS on the internet. Shared by the first run and the page Cloudflare.

export const LOCAL = 'http://localhost:8787'
export const doorOf = (doors: Door[], kind: Door['kind']) => doors.find(door => door.kind === kind)!

const STATES: Record<Door['state'], { tone: Tone; text: string }> = {
  off: { tone: 'neutral', text: 'Off' }, needsSecondStep: { tone: 'warning', text: 'Needs the authenticator app' }, needsAddress: { tone: 'warning', text: 'Needs an allowed address' },
  connecting: { tone: 'info', text: 'Connecting…' }, ready: { tone: 'success', text: 'Ready' },
}
export const DoorState = ({ door: { state, error } }: { door: Door }) =>
  error ? <Status tone="danger">Not working</Status> : <Status tone={STATES[state].tone}>{STATES[state].text}</Status>

export const DoorLink = ({ name }: { name: string }) => (
  <a href={`https://${name}`} target="_blank" rel="noreferrer" className="text-small text-text underline decoration-line-strong underline-offset-2 wrap-anywhere hover:decoration-current">{name}</a>
)

/** The state of the form with the main domain. The frame around it shows `fields` and runs `submit`, or asks `question`. */
export function useBaseForm({ base, doors, zones }: Addresses, onSaved: () => unknown) {
  const label = (kind: Door['kind'], usual: string) => doorOf(doors, kind)?.label || usual
  const [domain, setDomain] = useState(base || (zones.length === 1 ? zones[0]! : ''))
  const [vps, setVps] = useState(() => label('owner', 'vps'))
  const [dev, setDev] = useState(() => label('dev', 'dev'))
  const [isNaming, setIsNaming] = useState(!!base)
  const [error, setError] = useState('')
  const { isPending, set, question, answer } = useSetDomain()
  const host = hostOf(domain)
  const shown = host || 'example.com'
  const submit = () => {
    setError('')
    return set({
      name: host, path: '/addresses/base', body: { domain: host, vps: vps.trim(), dev: dev.trim() }, success: `Your VPS has the address ${vps.trim()}.${host}`, then: onSaved,
      onError: e => {
        setError(e.message)
        // One of the two names is used for something else.
        if (e instanceof ApiError && e.status === 409) setIsNaming(true)
      },
    })
  }
  const first = (name: string, value: string, onChange: (value: string) => void) => (
    <LabelledField label={name} required maxLength={63} pattern="[a-z0-9]([a-z0-9\-]*[a-z0-9])?" title="Lowercase letters, digits and hyphens" autoComplete="off" autoCapitalize="none" spellCheck={false} value={value} onChange={e => onChange(e.target.value)} />
  )
  const fields = (
    <>
      {base ? error && <p role="alert" className="text-danger wrap-anywhere">{error}</p> : <div className="flex flex-col gap-2">
        <LabelledField label="Your domain" hint={error ? undefined : 'The main domain, as it is in your Cloudflare account.'} placeholder="example.com" required aria-invalid={!!error} autoComplete="off" autoCapitalize="none" spellCheck={false}
          value={domain} onChange={e => { setDomain(e.target.value); setError('') }} />
        {error && <p role="alert" className="text-danger wrap-anywhere">{error}</p>}
        {zones.length > 0 && <div className="flex flex-wrap items-center gap-2">
          <span className="text-text-muted">In your account:</span>
          {zones.map(zone => <Button key={zone} className="max-w-full" aria-pressed={zone === host} onClick={() => { setDomain(zone); setError('') }}><span className="truncate">{zone}</span></Button>)}
        </div>}
      </div>}
      <ul className="flex flex-col gap-3">
        <NameFor name={`${vps.trim() || 'vps'}.${shown}`}>For you alone. It opens only from networks that you allow and in browsers that you approve, with your password and a code.</NameFor>
        <NameFor name={`${dev.trim() || 'dev'}.${shown}`}>For developers. Everybody can open its sign-in page, but only people that you add get in.</NameFor>
        <NameFor name={`project.${shown}`}>For each instance that you publish without a domain of its own.</NameFor>
      </ul>
      {isNaming ? <div className="grid grid-cols-2 items-end gap-4">{first('First part for you', vps, setVps)}{first('First part for developers', dev, setDev)}</div>
        : <button type="button" className="w-fit text-micro text-text-muted underline underline-offset-2" onClick={() => setIsNaming(true)}>Use other first parts than vps and dev</button>}
    </>
  )
  return { fields, submit, isPending, question, answer }
}

const NameFor = ({ name, children }: { name: string; children: ReactNode }) => (
  <li><span className="text-text wrap-anywhere">{name}</span><br /><span className="text-text-muted">{children}</span></li>
)

/** The state of the form that allows a network: the one of the VPS, or one that is typed. */
export function useAllowForm({ here, allowed }: Addresses, isTyped: boolean, onSaved: () => unknown) {
  const [name, setName] = useState(isTyped ? '' : 'Home')
  const [range, setRange] = useState('')
  const submit = async () => {
    await api('/addresses/allowed', 'POST', isTyped ? { name: name.trim(), range: range.trim() } : { name: name.trim(), here: true })
    await onSaved()
  }
  const fields = (
    <>
      {isTyped
        ? <LabelledField label="Address" hint="An IPv4 or IPv6 address, or a range up to /24 or /48. A website that says “what is my IP” tells it to you on that network." placeholder="203.0.113.7" required autoComplete="off" autoCapitalize="none" spellCheck={false}
          value={range} onChange={e => setRange(e.target.value)} />
        : <p>The network that the VPS is in: <span className="font-mono text-text wrap-anywhere">{here}</span></p>}
      <LabelledField label="Name" hint="So that you know it again." placeholder="Office" required maxLength={40} autoComplete="off" value={name} onChange={e => setName(e.target.value)} />
      {!isTyped && <p>Your internet provider can change this address. Then allow the new one at {LOCAL}. If the page does not open on one of your devices, that device may use another address, often an IPv6 one. Add it by hand on the page Cloudflare.</p>}
    </>
  )
  return { fields, submit, isKnown: here !== '', isDone: allowed.some(({ isHere }) => isHere) }
}
