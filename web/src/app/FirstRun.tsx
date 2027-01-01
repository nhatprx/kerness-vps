import { Check } from 'lucide-react'
import { useEffect, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { doorOf, DoorLink, DoorState, LOCAL, useAllowForm, useBaseForm } from '../pages/AddressParts.tsx'
import { ConnectPanel, useReturn } from '../pages/CloudflareConnect.tsx'
import { useSecondStepSetup } from '../pages/SecondStepParts.tsx'
import { usePoll } from '../lib.ts'
import type { Addresses, CloudflareState } from '../types.ts'
import { Button } from '../ui/Button.tsx'
import { ConfirmModal } from '../ui/ConfirmModal.tsx'
import { Loading, Notice } from '../ui/Notice.tsx'
import { Panel } from '../ui/Panel.tsx'
import { Status } from '../ui/Status.tsx'
import { ThemeSwitch } from '../ui/ThemeSwitch.tsx'
import { useAction } from '../ui/useAction.ts'
import { Mark } from './Mark.tsx'

const STEPS = ['Cloudflare', 'Domain', 'Authenticator app', 'Your network', 'Done']
const [CLOUDFLARE, DOMAIN, APP, NETWORK, DONE] = [0, 1, 2, 3, 4]

const doneOf = (own: Addresses, cloudflare: CloudflareState) => [cloudflare.kind !== '', own.base !== '', own.secondStep, own.allowed.length > 0]

/** Shown once to the owner of a new VPS: from no address to vps.example.com. Every step can wait, and is on the page Cloudflare too. */
export function FirstRun({ onClose }: { onClose: () => void }) {
  const { data: own, error, reload } = usePoll<Addresses>('/addresses', 5000)
  const { data: cloudflare, error: cloudflareError, reload: reloadCloudflare } = usePoll<CloudflareState>('/cloudflare', 30_000)
  /** null until the first step that is not done is known. It is not looked for again, because a step may still have something to show, such as recovery codes. */
  const [step, setStep] = useState<number | null>(null)
  /** Recovery codes are on the page, and never again. */
  const [isKept, setIsKept] = useState(false)
  const reloadAll = async () => { await Promise.all([reload(), reloadCloudflare()]) }
  const { isFinishing, failure, setFailure } = useReturn(reloadAll)
  const isKnown = !!own && !!cloudflare
  useEffect(() => {
    if (!isKnown || isFinishing || step !== null) return
    const first = doneOf(own, cloudflare).indexOf(false)
    setStep(first < 0 ? DONE! : first)
  }, [isKnown, isFinishing, step])

  const heading = useRef<HTMLHeadingElement>(null)
  // Whoever cannot see the page change hears the new step.
  useEffect(() => { if (step !== null) heading.current?.focus() }, [step])

  const done = isKnown ? doneOf(own, cloudflare) : []
  /** The end of whoever has no domain, or does not want to connect it now. */
  const isWithout = step === DONE && !done[CLOUDFLARE!]
  const goOn = (from: number) => {
    const open = [CLOUDFLARE, DOMAIN, APP, NETWORK].find(one => one! > from && !done[one!] && !(one === NETWORK && own!.here === ''))
    setStep(open ?? DONE!)
  }
  const later = <T,>(from: T) => () => goOn(from as number)
  return (
    <div className="flex min-h-dvh flex-col bg-page">
      <header className="flex h-16 shrink-0 items-center justify-between gap-6 px-4 sm:px-6">
        <span className="flex items-center gap-3 text-regular"><Mark />Kerness</span>
        <ThemeSwitch />
      </header>
      <main className="mx-auto flex w-full max-w-180 flex-col gap-5 px-4 pt-4 pb-16 sm:pt-10">
        <div className="flex flex-wrap items-start justify-between gap-3">
          <div className="min-w-0 flex-1 basis-72">
            <h1 ref={heading} tabIndex={-1} className="text-display outline-none">{isWithout ? 'Your VPS is ready' : 'Give your VPS an address'}</h1>
            <p className="mt-1 text-mini text-text-secondary">{isWithout ? 'It works without a domain.'
              : 'Then you open this dashboard in any browser, without a key file, and your instances get addresses too. This needs a domain of your own at Cloudflare, and then takes about 5 minutes. Without one, everything works on your connected devices.'}</p>
          </div>
          {step !== DONE && !isKept && <Button onClick={onClose}>Do this later</Button>}
        </div>
        {!isWithout && <Progress step={step} done={done} />}
        {failure && <Notice tone="danger">{failure}</Notice>}
        {isFinishing ? <p role="status" className="text-mini text-text-muted">Connecting with Cloudflare…</p>
          : !isKnown || step === null ? <Loading error={error ?? cloudflareError} />
          : step === CLOUDFLARE ? <ConnectPanel state={cloudflare} onCancel={() => setStep(DONE!)} cancelName="Later" onChanged={reloadCloudflare} onConnected={async () => { setFailure(''); await reloadAll(); setStep(DOMAIN!) }} />
          : step === DOMAIN ? <Domain own={own} onLater={later(DOMAIN)} onReload={reloadAll} onDone={async () => { await reload(); goOn(DOMAIN!) }} />
          : step === APP ? <App onLater={later(APP)} onCodes={() => setIsKept(true)} onDone={async () => { setIsKept(false); await reload(); goOn(APP!) }} />
          : step === NETWORK ? <Network own={own} onLater={later(NETWORK)} onDone={async () => { await reload(); goOn(NETWORK!) }} />
          : isWithout ? <Without onClose={onClose} />
          : <Done own={own} done={done} onClose={onClose} />}
      </main>
    </div>
  )
}

function Progress({ step, done }: { step: number | null; done: boolean[] }) {
  return (
    <ol aria-label="Steps" className="flex gap-1.5">
      {STEPS.map((name, i) => {
        const isDone = done[i] ?? step === DONE, isHere = i === step
        return (
          <li key={name} aria-current={isHere ? 'step' : undefined} className={`min-w-0 border-t-2 pt-2 text-micro ${isHere ? 'flex-3 sm:flex-1' : 'flex-1'} ${isHere ? 'border-text text-text' : isDone ? 'border-success-mark text-text-muted' : 'border-line-strong text-text-muted'}`}>
            <span className={`flex items-center gap-1.5 ${isHere ? '' : 'max-sm:sr-only'}`}>
              {isDone && !isHere ? <Check aria-label="Done:" size={14} className="shrink-0 text-success-mark" /> : <span className="tabular-nums">{i + 1}</span>}<span className="truncate">{name}</span>
            </span>
          </li>
        )
      })}
    </ol>
  )
}

interface FormProps { title: string; button: string; isDisabled: boolean; onSubmit: () => unknown; onLater?: (() => void) | undefined; children: ReactNode }

const Form = ({ title, button, isDisabled, onSubmit, onLater, children }: FormProps) => (
  <form onSubmit={e => { e.preventDefault(); void onSubmit() }}>
    <Panel title={title} bodyClass="flex flex-col gap-4 p-4 text-mini text-text-secondary" footer={<>
      {onLater && <Button disabled={isDisabled} onClick={onLater}>Later</Button>}
      <Button type="submit" look="primary" className="min-w-20" disabled={isDisabled}>{button}</Button>
    </>}>{children}</Panel>
  </form>
)

interface StepProps { onLater: () => void; onDone: () => Promise<void> }

function Domain({ own, onReload, onLater, onDone }: StepProps & { own: Addresses; onReload: () => Promise<void> }) {
  const { fields, submit, isPending, question, answer } = useBaseForm(own, onDone)
  if (own.zones.length === 0) return (
    <Form title="Your domain" button="Look again" isDisabled={false} onSubmit={onReload} onLater={onLater}>
      <p>There is no domain in this Cloudflare account yet. <a href="https://dash.cloudflare.com/?to=/:account/add-site" target="_blank" rel="noreferrer" className="text-text underline underline-offset-2">Add a domain at Cloudflare first</a>. You can also buy one there.</p>
    </Form>
  )
  return (
    <>
      <Form title="Your domain" button={isPending ? 'Setting up…' : 'Use this domain'} isDisabled={isPending} onSubmit={submit} onLater={onLater}>{fields}</Form>
      {question && <ConfirmModal confirmation={question} onClose={answer} />}
    </>
  )
}

function App({ onCodes, onLater, onDone }: StepProps & { onCodes: () => void }) {
  const { stage, submit, fields, isSaved, button } = useSecondStepSetup()
  const { isPending, run } = useAction()
  const isShowingCodes = stage === 'codes'
  // Before the browser draws them: a button that leaves the page must not be there for a moment.
  useLayoutEffect(() => { if (isShowingCodes) onCodes() }, [isShowingCodes])
  return (
    <Form title={isShowingCodes ? 'Recovery codes' : 'Authenticator app'} button={isShowingCodes ? 'Next' : button} isDisabled={isPending || (isShowingCodes && !isSaved)}
      onSubmit={() => (isShowingCodes ? onDone() : run(submit))} onLater={isShowingCodes ? undefined : onLater}>
      {stage === 'password' && <p>Over the internet, a password alone is not enough. You also type a code from an app on your phone. Your connected devices never ask for it.</p>}
      {fields}
    </Form>
  )
}

function Network({ own, onLater, onDone }: StepProps & { own: Addresses }) {
  const { fields, submit } = useAllowForm(own, false, onDone)
  const { isPending, run } = useAction()
  const name = own.base ? doorOf(own.doors, 'owner').name : 'The address of your VPS'
  return (
    <Form title="Allow your network" button="Allow this network" isDisabled={isPending} onSubmit={() => run(submit)} onLater={onLater}>
      <p>{name} opens only from networks that you allow. To everybody else it shows nothing, not even the sign-in page.</p>
      {fields}
    </Form>
  )
}

/** Nothing is left to do here: the other steps are only for an address on the internet. */
const Without = ({ onClose }: { onClose: () => void }) => (
  <Panel title="Without a domain" bodyClass="flex flex-col gap-4 p-4 text-mini text-text-secondary" footer={<Button look="primary" onClick={onClose}>Open the dashboard</Button>}>
    <p>You open the dashboard at {LOCAL} on your connected devices. On the page Devices, you add more of them.</p>
    <p>Your instances run as they would with a domain. Only you can open them, on a computer with VPS Connect.</p>
    <p>To let others open them, connect a domain on the page Cloudflare. You can do that at any time, and what you have made until then stays as it is.</p>
  </Panel>
)

const LEFT = ['Connect Cloudflare', 'Choose your domain', 'Set up the authenticator app', 'Allow a network']

function Done({ own: { base, doors }, done, onClose }: { own: Addresses; done: boolean[]; onClose: () => void }) {
  const left = LEFT.filter((_, i) => !done[i])
  return (
    <Panel title={left.length === 0 ? 'Your VPS has an address' : 'Almost there'} bodyClass="flex flex-col gap-4 p-4 text-mini text-text-secondary" footer={<Button look="primary" onClick={onClose}>Open the dashboard</Button>}>
      {base && <ul className="divide-y divide-line rounded-frame border border-line">
        {doors.map(door => (
          <li key={door.kind} className="px-4 py-3">
            <p className="flex flex-wrap items-center gap-x-3 gap-y-1"><DoorLink name={door.name} /><DoorState door={door} /></p>
            <p className="mt-0.5 text-text-muted">{door.kind === 'owner' ? 'For you, from the networks that you allow, in the browsers that you approve.' : 'For developers. Add them on the page People, with what they may use.'}</p>
          </li>
        ))}
      </ul>}
      {left.length > 0 && <div><p>Still to do, on the page Cloudflare:</p><ul className="mt-1.5 flex flex-col gap-1.5">{left.map(one => <li key={one}><Status tone="warning">Later</Status> <span className="ml-1 text-text">{one}</span></li>)}</ul></div>}
      {base && <p>When you open {doorOf(doors, 'owner').name} in a browser for the first time, it shows a code. Approve it here, on the page Devices.</p>}
      {base && <p>A new name can take a few minutes until every network knows it.</p>}
      <p>{LOCAL} always works on your connected devices. It is your way back in if you ever lock yourself out.</p>
    </Panel>
  )
}
