import { useId, useState, type ComponentProps } from 'react'
import { goToCloudflare } from '../app/routes.ts'
import { api, ApiError, usePoll } from '../lib.ts'
import type { CloudflareState, Domain, Progress } from '../types.ts'
import { Button } from '../ui/Button.tsx'
import type { Confirmation } from '../ui/ConfirmModal.tsx'
import { LabelledField } from '../ui/LabelledField.tsx'
import { Notice } from '../ui/Notice.tsx'
import { Status } from '../ui/Status.tsx'
import { useToast } from '../ui/toast.tsx'
import { useAction, useWhileShown } from '../ui/useAction.ts'

// What all places have in common that give a domain name to something.

type Named = Pick<Domain, 'name'> & { progress?: Progress | undefined }

/** All names that lead to a project or a site, or that nobody else can open it. */
export const Names = ({ names }: { names: Named[] }) => names.length > 0
  ? <div className="flex min-w-0 flex-col">{[...new Map(names.map(one => [one.name, one])).values()].map(one => <DomainLink key={one.name} domain={one} />)}</div>
  : <Status tone="neutral">Private</Status>

/** People often paste the whole address. */
export const hostOf = (typed: string) => typed.trim().toLowerCase().replace(/^https?:\/\//, '').replace(/\/.*$/, '')

const link = 'block truncate text-text underline decoration-line-strong underline-offset-2 hover:decoration-current'
const HOW_FAR: Record<Progress['state'], string> = {
  creating: 'Creating the address…', late: 'Takes longer than usual', silent: 'The app does not answer', unchecked: 'Not checked',
}
export const isComing = (progress: Progress | undefined) => progress?.state === 'creating' || progress?.state === 'late'

/** A new address is only text until it works. Browsers look up the names of links before anyone opens them, and then a network remembers for a long time that the name is not there. */
export const DomainLink = ({ domain: { name, progress } }: { domain: Named }) => (
  <span className="block min-w-0">
    {isComing(progress) ? <span className="block truncate text-text">{name}</span>
      : <a href={`https://${name}`} target="_blank" rel="noreferrer" className={link}>{name}</a>}
    {progress && <span className="block truncate text-micro text-text-muted">{HOW_FAR[progress.state]}</span>}
  </span>
)

/** What to do about a new address that does not work yet, where there is room for it. */
export function ProgressNotes({ names }: { names: Named[] }) {
  const has = (state: Progress['state']) => names.filter(({ progress }) => progress?.state === state)
  const late = has('late'), silent = has('silent')
  return (
    <div role="status" className="flex flex-col gap-2 empty:hidden">
      {has('creating').length > 0 && <Notice tone="info">Creating the address. This usually takes less than a minute, and the link appears when it works.</Notice>}
      {late.map(({ name, progress }) => <Notice key={name} tone="warning">
        {name} takes longer than usual. {progress?.problem ? `${progress.problem}. ` : ''}The VPS goes on trying. Do not open it before the link appears: your network could remember for half an hour that it does not exist.
      </Notice>)}
      {silent.map(({ name }) => <Notice key={name} tone="warning">{name} works, but nothing answers behind it. Is the app running, and is this its port?</Notice>)}
      {has('unchecked').length > 0 && <Notice tone="info">The VPS cannot check from its network whether the address works. Open it to find out.</Notice>}
    </div>
  )
}

/** For what the VPS cannot do in a project: the app itself answers there. A static site leads visitors to HTTPS by itself. */
export const HttpsHint = () => (
  <p>
    Who types http:// stays without HTTPS, unless your app sends them on. To do that for all your addresses, turn on <span className="text-text">Always Use HTTPS</span> once{' '}
    <a href="https://dash.cloudflare.com/?to=/:account/:zone/ssl-tls/edge-certificates" target="_blank" rel="noreferrer" className="text-text underline decoration-line-strong underline-offset-2 hover:decoration-current">at Cloudflare</a>.
  </p>
)

interface Cloudflare { isMissing: boolean; error: string | null; zones: string[] }

/** Whether names can be set up at all. Nothing is missing as long as that is not known: the server refuses by itself. */
export function useCloudflare(): Cloudflare {
  const { data } = usePoll<CloudflareState>('/cloudflare', 5000)
  return { isMissing: data?.kind === '', error: data?.error ?? null, zones: data?.zones.filter(({ status }) => status === 'active').map(({ name }) => name) ?? [] }
}

/** The way to the page Cloudflare, in a form that needs it. Nothing while all is well. */
export function CloudflareNotice({ cloudflare: { isMissing, error } }: { cloudflare: Cloudflare }) {
  if (isMissing) return (
    <div className="flex flex-wrap items-center justify-between gap-3 rounded-frame border border-line px-4 py-3">
      <p className="min-w-0 flex-1 basis-48">{error ?? 'Connect the VPS with your Cloudflare account first. You only do this once.'}</p>
      <Button look="primary" onClick={goToCloudflare}>Connect Cloudflare</Button>
    </div>
  )
  return error && <Notice tone="warning">{error}. <button type="button" className="underline underline-offset-2" onClick={goToCloudflare}>Open the page Cloudflare</button></Notice>
}

type FieldProps = Omit<ComponentProps<'input'>, 'onChange'> & { label: string; hint: string; zones: string[]; value: string; onChange: (value: string) => void }

/** Takes a domain name, and offers those that are at Cloudflare. */
export function DomainField({ zones, value, onChange, label, hint, placeholder, required }: FieldProps) {
  const list = useId()
  return (
    <div className="min-w-0">
      <LabelledField label={label} hint={hint} placeholder={placeholder} required={required} list={list} autoComplete="off" autoCapitalize="none" spellCheck={false} value={value} onChange={e => onChange(e.target.value)} />
      <datalist id={list}>{offers(hostOf(value), zones).map(name => <option key={name} value={name} />)}</datalist>
    </div>
  )
}

/** Browsers only show what goes on from the typed text, so after "shop" the domains need it in front. */
export function offers(typed: string, zones: string[]): string[] {
  const first = typed.split('.')[0]
  return zones.map(zone => (!first || zone.startsWith(typed) ? zone : `${first}.${zone}`)).filter(name => name !== typed)
}

/** Without `onError`, an error is a toast. */
interface NewName { name: string; path: string; body?: object; success: string; then: () => unknown; onError?: (e: Error) => void }

/** Gives a name to something here. When Kerness on another VPS made it, `question` is what to ask the owner before it is taken away there. */
export function useSetDomain() {
  const toast = useToast()
  const { isPending, run } = useAction()
  const [question, setQuestion] = useState<Confirmation | null>(null)
  const whileShown = useWhileShown((work: () => void) => work())
  const set = ({ name, path, body, success, then, onError }: NewName) => run(async () => {
    const send = async (takeOver: boolean) => {
      await api(path, 'PUT', { ...body, takeOver })
      toast(success)
      await then()
    }
    try { await send(false) } catch (e) {
      if (!(e instanceof ApiError) || e.body.otherVPS !== true) {
        if (!onError) throw e
        onError(e as Error)
        return
      }
      let isAsked = false
      whileShown(() => {
        isAsked = true
        setQuestion({
          title: `Use ${name} here?`, button: 'Use it here', action: () => send(true),
          text: `${name} was set up by Kerness on another VPS, or before this one was installed again. If the other VPS still runs, the name stops leading there.`,
        })
      })
      // The form was closed meanwhile, so nobody can answer.
      if (!isAsked) throw e
    }
  })
  return { isPending, set, question, answer: () => setQuestion(null) }
}
