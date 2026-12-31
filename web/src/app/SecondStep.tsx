import { useEffect, useState } from 'react'
import { api, startSession, type ApiError, type NextStep } from '../lib.ts'
import { AppFields, codeOf, RecoveryCodes } from '../pages/SecondStepParts.tsx'
import type { AppSecret } from '../types.ts'
import { LabelledField } from '../ui/LabelledField.tsx'
import { Entrance } from './Entrance.tsx'

interface Props { step: NextStep; onDone: () => void; onBack: (error: string) => void }

/** After the password, at the addresses on the internet: a code, or the setup of the app for a developer who has none yet. */
export function SecondStep({ step: { next, ticket }, onDone, onBack }: Props) {
  const isSetup = next === 'setup'
  const [secret, setSecret] = useState<AppSecret | null>(null)
  const [usesRecovery, setUsesRecovery] = useState(false)
  const [code, setCode] = useState('')
  const [codes, setCodes] = useState<string[] | null>(null)
  const [isSaved, setIsSaved] = useState(false)
  const [error, setError] = useState('')
  const [isPending, setIsPending] = useState(false)
  const fail = (e: ApiError) => {
    // The ticket has ended, so it goes on with the password.
    if (e.body.restart === true) onBack(e.message)
    else setError(e.message)
  }
  useEffect(() => {
    let stop = false
    if (isSetup) api<AppSecret>('/login/setup', 'POST', { ticket }).then(answer => { if (!stop) setSecret(answer) }, (e: ApiError) => { if (!stop) fail(e) })
    return () => { stop = true }
  }, [ticket, isSetup])

  const submit = async () => {
    if (codes) return onDone()
    setIsPending(true)
    try {
      const { recovery } = await startSession('/login/code', 'POST', { ticket, code: usesRecovery ? code.trim() : codeOf(code) })
      setError('')
      if (recovery?.length) setCodes(recovery)
      else onDone()
    } catch (e) { setCode(''); fail(e as ApiError) } finally { setIsPending(false) }
  }
  const link = 'w-fit text-mini text-text-muted underline underline-offset-2 hover:text-text'
  const back = <button type="button" className={link} onClick={() => onBack('')}>Back to the password</button>

  if (codes) return (
    <Entrance title="Recovery codes" error="" button="Open the dashboard" isDisabled={!isSaved} onSubmit={submit}>
      <div className="flex flex-col gap-4 text-mini text-text-secondary"><RecoveryCodes codes={codes} isSaved={isSaved} onSaved={setIsSaved} /></div>
    </Entrance>
  )
  if (isSetup) return (
    <Entrance title="Protect your account" error={error} button="Check the code" isDisabled={isPending || !secret || !code.trim()} onSubmit={submit}>
      <div className="flex flex-col gap-4 text-mini text-text-secondary">
        <p>From now on, signing in here takes your password and a code from your phone.</p>
        {secret && <AppFields secret={secret} code={code} onCode={setCode} />}
      </div>
      {back}
    </Entrance>
  )
  return (
    <Entrance title="Enter your code" error={error} button={isPending ? 'Signing in…' : 'Sign in'} isDisabled={isPending || !code.trim()} onSubmit={submit}>
      {usesRecovery
        ? <LabelledField key="recovery" label="Recovery code" hint="One of the codes that you saved. Each works once." className="[&_input]:h-10 [&_input]:font-mono" autoFocus autoComplete="off" autoCapitalize="none" spellCheck={false} value={code} onChange={e => setCode(e.target.value)} />
        : <LabelledField key="app" label="Code from the app" hint="Open your authenticator app, and type the 6 digits for this VPS." className="[&_input]:h-10 [&_input]:font-mono [&_input]:text-title [&_input]:tracking-widest" autoFocus
          inputMode="numeric" autoComplete="one-time-code" maxLength={9} value={code} onChange={e => setCode(e.target.value)} />}
      <button type="button" className={link} onClick={() => { setUsesRecovery(!usesRecovery); setCode(''); setError('') }}>{usesRecovery ? 'Use a code from the app' : 'No phone? Use a recovery code'}</button>
      {back}
    </Entrance>
  )
}
