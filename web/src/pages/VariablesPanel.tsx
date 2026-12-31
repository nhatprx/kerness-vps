import { useState } from 'react'
import { Button } from '../ui/Button.tsx'
import { Panel } from '../ui/Panel.tsx'
import { useToast } from '../ui/toast.tsx'
import { useAction } from '../ui/useAction.ts'
import { useVariables, VariableRows } from './Variables.tsx'

interface Props {
  /** The names of those that are stored. */
  stored: string[]
  /** The names that come from databases. */
  added?: string[]
  placeholder: string
  hint: string
  onSave: (env: Record<string, string | null>) => Promise<void>
}

/** The variables of an instance. After a save, the values that were typed are gone from the page. */
export function VariablesPanel({ onSave, ...props }: Props) {
  const [saves, setSaves] = useState(0)
  return <VariablesForm key={saves} {...props} onSave={async env => { await onSave(env); setSaves(count => count + 1) }} />
}

function VariablesForm({ stored, added = [], placeholder, hint, onSave }: Props) {
  const variables = useVariables(stored)
  const { isPending, run } = useAction()
  const toast = useToast()
  const isSame = variables.list.length === stored.length && variables.list.every(({ value }) => value === null)
  const save = () => {
    const env = variables.read()
    if (!env) return toast('Two variables have the same name.', true)
    void run(() => onSave(env), 'Saved')
  }
  return (
    <form onSubmit={e => { e.preventDefault(); save() }} className="shrink-0">
      <Panel title="Variables" footer={<Button type="submit" look="primary" disabled={isPending || isSame}>Save</Button>}>
        <div className="flex max-w-180 flex-col gap-3 text-mini text-text-secondary">
          {variables.list.length === 0 && <p>None yet.</p>}
          <VariableRows variables={variables} placeholder={placeholder} />
          {added.length > 0 && <p>From databases: <span className="text-text">{added.join(', ')}</span>. A variable of your own with the same name takes its place.</p>}
          <p className="text-micro text-text-muted">{hint}</p>
        </div>
      </Panel>
    </form>
  )
}
