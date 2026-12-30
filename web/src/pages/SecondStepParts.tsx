import { useState } from 'react'
import { api } from '../lib.ts'
import type { AppSecret } from '../types.ts'
import { Button } from '../ui/Button.tsx'
import { Checkbox } from '../ui/Checkbox.tsx'
import { LabelledField } from '../ui/LabelledField.tsx'
import { QrCode } from '../ui/QrCode.tsx'
import { useCopy } from '../ui/useAction.ts'

// The second step of signing in: a code from an authenticator app. Shared by the sign-in, the first run and the account.

/** Apps show the code in two groups. */
export const codeOf = (typed: string) => typed.replace(/\s/g, '')

export const CodeField = ({ value, onChange, autoFocus }: { value: string; onChange: (value: string) => void; autoFocus?: boolean }) => (
  <LabelledField label="Code from the app" hint="6 digits. The app shows a new one every 30 seconds." required autoFocus={autoFocus} inputMode="numeric" autoComplete="one-time-code" pattern="\s*[0-9]{3}\s*[0-9]{3}\s*" title="6 digits" maxLength={9}
    className="[&_input]:font-mono [&_input]:tracking-widest" value={value} onChange={e => onChange(e.target.value)} />
)

/** What the app needs, and the first code that proves that it has it. */
export function AppFields({ secret: { secret, uri }, code, onCode }: { secret: AppSecret; code: string; onCode: (code: string) => void }) {
  const copy = useCopy()
  return (
    <>
      <p>Scan this with an authenticator app on your phone, such as Google Authenticator, Microsoft Authenticator, 1Password or Aegis.</p>
      <div className="flex flex-wrap items-center gap-x-5 gap-y-3">
        <QrCode text={uri} label="QR code for the authenticator app" />
        <div className="min-w-0 flex-1 basis-40">
          <p>Or type this key into the app:</p>
          <p aria-label="Key for the app" className="mt-1.5 font-mono text-text wrap-anywhere select-all">{secret.replace(/(.{4})(?=.)/g, '$1 ')}</p>
          <div className="mt-2 flex flex-wrap items-center gap-x-3 gap-y-2">
            <Button onClick={() => copy(secret)}>Copy key</Button>
            <a href={uri} className="text-micro text-text-muted underline underline-offset-2">Open the app on this device</a>
          </div>
        </div>
      </div>
      <CodeField value={code} onChange={onCode} />
    </>
  )
}

/** Shown once. Whoever shows it lets nobody go on before the tick. */
export function RecoveryCodes({ codes, isSaved, onSaved }: { codes: string[]; isSaved: boolean; onSaved: (isSaved: boolean) => void }) {
  const copy = useCopy()
  return (
    <>
      <p>If you lose your phone, each of these codes lets you in once in place of a code from the app. Keep them where you keep your passwords. They are shown only now.</p>
      <ul aria-label="Recovery codes" className="grid grid-cols-[repeat(auto-fill,minmax(19ch,1fr))] gap-x-4 gap-y-1 rounded-control border border-line bg-control px-4 py-3 font-mono text-mini text-text select-all">
        {codes.map(code => <li key={code} className="whitespace-nowrap">{code}</li>)}
      </ul>
      <div className="flex flex-wrap items-center justify-between gap-3">
        <Checkbox isChecked={isSaved} onChange={onSaved}>I have saved them</Checkbox>
        <Button onClick={() => copy(codes.join('\n'))}>Copy</Button>
      </div>
    </>
  )
}

/** Sets it up for the person who is signed in: password, app, recovery codes. The frame around it runs `submit`, and closes after 'codes'. */
export function useSecondStepSetup() {
  const [password, setPassword] = useState('')
  const [secret, setSecret] = useState<AppSecret | null>(null)
  const [code, setCode] = useState('')
  const [codes, setCodes] = useState<string[] | null>(null)
  const [isSaved, setIsSaved] = useState(false)
  const stage = codes ? 'codes' : secret ? 'app' : 'password'
  const submit = async () => {
    if (!secret) { setSecret(await api<AppSecret>('/second-step/begin', 'POST', { password })); return }
    try { setCodes((await api<{ recovery: string[] }>('/second-step/confirm', 'POST', { code: codeOf(code) })).recovery) } finally { setCode('') }
  }
  const fields = codes ? <RecoveryCodes codes={codes} isSaved={isSaved} onSaved={setIsSaved} />
    : secret ? <AppFields secret={secret} code={code} onCode={setCode} />
    : <LabelledField label="Your password" hint="The one that you sign in to the dashboard with." type="password" required autoComplete="current-password" value={password} onChange={e => setPassword(e.target.value)} />
  return { stage, submit, fields, isSaved, button: { password: 'Next', app: 'Check the code', codes: 'Done' }[stage] }
}
