import { useState } from 'react'
import { LabelledField } from './LabelledField.tsx'
import { Modal } from './Modal.tsx'
import { useAction, useWhileShown } from './useAction.ts'

export interface Confirmation {
  title: string
  text: string
  button: string
  isDanger?: boolean
  /** Has to be typed first. For what cannot be undone. */
  typeName?: string
  action: () => Promise<unknown>
}

/** Stays open when the action fails, so it can be tried again. */
export function ConfirmModal({ confirmation, onClose }: { confirmation: Confirmation; onClose: () => void }) {
  const { title, text, button, isDanger, typeName, action } = confirmation
  const [typed, setTyped] = useState('')
  const { isPending, run } = useAction()
  const close = useWhileShown(onClose)
  const submit = async () => { if (await run(action)) close() }
  return (
    <Modal title={title} submitLabel={button} isDanger={isDanger} isPending={isPending || (!!typeName && typed !== typeName)} onSubmit={submit} onClose={onClose}>
      <p className="whitespace-pre-line">{text}</p>
      {typeName && <LabelledField label={`Type "${typeName}" to confirm`} autoComplete="off" autoCapitalize="none" spellCheck={false} value={typed} onChange={e => setTyped(e.target.value)} />}
    </Modal>
  )
}
