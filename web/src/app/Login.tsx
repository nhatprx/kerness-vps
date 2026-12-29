import { CircleAlert } from 'lucide-react'
import { useState } from 'react'
import { api } from '../lib.ts'
import { Button } from '../ui/Button.tsx'
import { LabelledField } from '../ui/LabelledField.tsx'
import { ThemeSwitch } from '../ui/ThemeSwitch.tsx'
import { Mark } from './Mark.tsx'

export function Login({ onDone }: { onDone: () => void }) {
  const [password, setPassword] = useState('')
  const [error, setError] = useState('')
  const [isPending, setIsPending] = useState(false)
  const submit = async () => {
    setIsPending(true)
    try { await api('/login', 'POST', { password }); onDone() } catch (e) { setError((e as Error).message); setPassword('') } finally { setIsPending(false) }
  }
  return (
    <div className="flex min-h-dvh flex-col bg-panel dark:bg-page">
      <header className="flex h-16 shrink-0 items-center justify-between gap-6 px-6">
        <span className="flex items-center gap-3 text-regular"><Mark />VPS Control</span>
        <ThemeSwitch />
      </header>
      <main className="flex flex-1 items-center justify-center p-6 pb-22">
        <form onSubmit={e => { e.preventDefault(); void submit() }} className="flex w-100 max-w-full flex-col gap-4 rounded-modal border border-line bg-page p-8 dark:bg-panel">
          <h1 className="mb-2 text-display">Đăng nhập</h1>
          {/* Lets password managers keep the password under a name. */}
          <input type="text" name="username" autoComplete="username" value="admin" readOnly hidden />
          <LabelledField label="Mật khẩu" className="[&_input]:h-10" type="password" autoFocus autoComplete="current-password" value={password} onChange={e => setPassword(e.target.value)} />
          {error && <p role="alert" className="flex gap-2 text-mini text-danger"><CircleAlert aria-hidden size={16} className="mt-0.5 shrink-0" />{error}</p>}
          <Button type="submit" look="primary" className="h-10 w-full" disabled={isPending || !password}>{isPending ? 'Đang đăng nhập…' : 'Đăng nhập'}</Button>
        </form>
      </main>
    </div>
  )
}
