import { useState } from 'react'
import { api } from '../lib.ts'
import type { SecondStep } from '../types.ts'
import { Button } from '../ui/Button.tsx'
import { LabelledField } from '../ui/LabelledField.tsx'
import { Modal } from '../ui/Modal.tsx'
import { useAction, useWhileShown } from '../ui/useAction.ts'
import { useSecondStepSetup } from './SecondStepParts.tsx'

interface Props { state: SecondStep; isOwner: boolean; onChanged: () => unknown; onClose: () => void }

export const recoveryLeft = (left: number) => `${left} recovery code${left === 1 ? '' : 's'} left`

/** Turns the second step of the person who is signed in on or off. Which one stays the same while it is open: what is done must not change the form. */
export function SecondStepModal({ state, ...rest }: Props) {
  const [{ isOn, left }] = useState(state)
  return isOn ? <TurnOff left={left} {...rest} /> : <SetUp {...rest} />
}

function SetUp({ onChanged, onClose }: Omit<Props, 'state'>) {
  const { stage, submit, fields, isSaved, button } = useSecondStepSetup()
  const { isPending, run } = useAction()
  const close = useWhileShown(onClose)
  const go = async () => {
    if (stage === 'codes') close()
    else if (await run(submit) && stage === 'app') await onChanged()
  }
  return (
    <Modal title={stage === 'codes' ? 'Recovery codes' : 'Set up the second step'} size="medium" isKept={stage === 'codes'} onSubmit={go} onClose={onClose}
      footer={<Button type="submit" look="primary" disabled={isPending || (stage === 'codes' && !isSaved)}>{button}</Button>}>
      {stage === 'password' && <p>After your password, signing in over the internet then also asks for a code from an app on your phone. Your connected devices do not ask for it.</p>}
      {fields}
    </Modal>
  )
}

function TurnOff({ left, isOwner, onChanged, onClose }: Omit<Props, 'state'> & { left: number }) {
  const [password, setPassword] = useState('')
  const [code, setCode] = useState('')
  const { isPending, run } = useAction()
  const close = useWhileShown(onClose)
  const submit = async () => {
    if (!await run(() => api('/second-step', 'DELETE', { password, code: code.trim() }), 'The second step is off')) return
    await onChanged()
    close()
  }
  return (
    <Modal title="Second step" submitLabel="Turn off" isDanger isPending={isPending} onSubmit={submit} onClose={onClose}>
      <p>It is on, with {recoveryLeft(left)}. For another phone or new recovery codes, turn it off here and set it up again.</p>
      <p>{isOwner ? 'Without it, the address of your VPS on the internet opens for nobody. http://localhost:8787 keeps working on your connected devices.'
        : 'Without it, you set it up again the next time you sign in over the internet.'}</p>
      <LabelledField label="Your password" type="password" required autoComplete="current-password" value={password} onChange={e => setPassword(e.target.value)} />
      <LabelledField label="Code from the app, or a recovery code" required autoComplete="one-time-code" autoCapitalize="none" spellCheck={false} className="[&_input]:font-mono" value={code} onChange={e => setCode(e.target.value)} />
    </Modal>
  )
}
