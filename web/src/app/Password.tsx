import { useState } from 'react'
import { startSession } from '../lib.ts'
import { LabelledField } from '../ui/LabelledField.tsx'
import { Modal } from '../ui/Modal.tsx'
import { useAction, useWhileShown } from '../ui/useAction.ts'
import { Entrance } from './Entrance.tsx'

const MIN_LENGTH = 10

function useDraft() {
  const [draft, setDraft] = useState({ current: '', password: '', again: '' })
  const field = (key: keyof typeof draft, label: string, hint?: string) => (
    <LabelledField label={label} hint={hint} type="password" required autoComplete={key === 'current' ? 'current-password' : 'new-password'} minLength={key === 'password' ? MIN_LENGTH : undefined}
      value={draft[key]} onChange={e => setDraft({ ...draft, [key]: e.target.value })} />
  )
  const save = async () => {
    if (draft.password !== draft.again) throw new Error('The two new passwords are not the same')
    await startSession('/me/password', 'PUT', { current: draft.current, password: draft.password })
  }
  return { save, fields: (current: string) => <>{field('current', current)}{field('password', 'New password', `At least ${MIN_LENGTH} characters`)}{field('again', 'New password again')}</> }
}

/** The first sign-in, with the password that the owner passed on. Nothing else is possible before this. */
export function ChoosePassword({ onDone }: { onDone: () => void }) {
  const { save, fields } = useDraft()
  const [error, setError] = useState('')
  const [isPending, setIsPending] = useState(false)
  const submit = async () => {
    setIsPending(true)
    try { await save(); onDone() } catch (e) { setError((e as Error).message) } finally { setIsPending(false) }
  }
  return (
    <Entrance title="Choose your password" error={error} button="Save" isDisabled={isPending} onSubmit={submit}>
      <p className="text-mini text-text-secondary">The password you have now is temporary. Choose one that only you know.</p>
      {fields('Temporary password')}
    </Entrance>
  )
}

export function PasswordModal({ onClose }: { onClose: () => void }) {
  const { save, fields } = useDraft()
  const { isPending, run } = useAction()
  const close = useWhileShown(onClose)
  const submit = async () => { if (await run(save, 'Your password is changed')) close() }
  return (
    <Modal title="Change password" submitLabel="Save" isPending={isPending} onSubmit={submit} onClose={onClose}>
      <p>You are signed out on all your other devices.</p>
      {fields('Current password')}
    </Modal>
  )
}
