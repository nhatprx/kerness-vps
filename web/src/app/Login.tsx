import { useEffect, useState } from 'react'
import { api, nextStep, startSession, type NextStep } from '../lib.ts'
import { LabelledField } from '../ui/LabelledField.tsx'
import { Entrance, NoAnswer } from './Entrance.tsx'
import { SecondStep } from './SecondStep.tsx'

/** Asks for a name only on the devices of other people. The VPS knows the devices of the owner. */
export function Login({ onDone }: { onDone: () => void }) {
  const [asksName, setAsksName] = useState<boolean | null>(null)
  const [name, setName] = useState('')
  const [password, setPassword] = useState('')
  const [error, setError] = useState('')
  const [isPending, setIsPending] = useState(false)
  const [step, setStep] = useState<NextStep | null>(null)
  useEffect(() => {
    let retry: ReturnType<typeof setTimeout>, stop = false
    // Without an answer nothing is guessed: a try without the name would count as a wrong password.
    const ask = () => api<{ asksName: boolean }>('/login').then(form => { setAsksName(form.asksName); setError('') },
      (e: Error) => { setError(e.message); if (!stop) retry = setTimeout(ask, 3000) })
    void ask()
    return () => { stop = true; clearTimeout(retry) }
  }, [])
  const submit = async () => {
    setIsPending(true)
    try {
      const next = nextStep(await startSession('/login', 'POST', { name, password }))
      setError('')
      if (next) setStep(next)
      else onDone()
    } catch (e) { setError((e as Error).message); setPassword('') } finally { setIsPending(false) }
  }
  if (step) return <SecondStep step={step} onDone={onDone} onBack={why => { setStep(null); setPassword(''); setError(why) }} />
  if (asksName === null) return error ? <NoAnswer error={error} /> : null
  return (
    <Entrance title="Sign in" error={error} button={isPending ? 'Signing in…' : 'Sign in'} isDisabled={isPending || !password || (asksName && !name.trim())} onSubmit={submit}>
      {asksName
        ? <LabelledField label="Name" className="[&_input]:h-10" autoFocus autoComplete="username" autoCapitalize="none" spellCheck={false} value={name} onChange={e => setName(e.target.value)} />
        // Lets password managers keep the password under a name.
        : <input type="text" name="username" autoComplete="username" value="admin" readOnly hidden />}
      <LabelledField label="Password" className="[&_input]:h-10" type="password" autoFocus={!asksName} autoComplete="current-password" value={password} onChange={e => setPassword(e.target.value)} />
    </Entrance>
  )
}
