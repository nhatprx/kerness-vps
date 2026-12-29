import { useEffect, useState } from 'react'
import { api } from '../lib.ts'
import { LabelledField } from '../ui/LabelledField.tsx'
import { Entrance } from './Entrance.tsx'

/** Asks for a name only on the devices of members. The VPS knows the devices of the owner. */
export function Login({ onDone }: { onDone: () => void }) {
  const [asksName, setAsksName] = useState<boolean | null>(null)
  const [name, setName] = useState('')
  const [password, setPassword] = useState('')
  const [error, setError] = useState('')
  const [isPending, setIsPending] = useState(false)
  useEffect(() => { api<{ asksName: boolean }>('/login').then(form => setAsksName(form.asksName), (e: Error) => { setAsksName(false); setError(e.message) }) }, [])
  const submit = async () => {
    setIsPending(true)
    try { await api('/login', 'POST', { name, password }); onDone() } catch (e) { setError((e as Error).message); setPassword('') } finally { setIsPending(false) }
  }
  if (asksName === null) return null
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
