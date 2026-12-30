import { Trash2 } from 'lucide-react'
import { useRef, useState } from 'react'
import { Button } from '../ui/Button.tsx'
import { IconButton } from '../ui/IconButton.tsx'

/** `value` is null for a stored one that stays as it is. */
interface Variable { id: number; name: string; value: string | null }

/** The variables in a form. `stored` are the names of those that the VPS has. It never sends their values. */
export function useVariables(stored: string[] = []) {
  const [list, setList] = useState<Variable[]>(() => stored.map((name, id) => ({ id, name, value: null })))
  const nextId = useRef(list.length)
  return {
    list, stored,
    set: (id: number, part: Partial<Variable>) => setList(all => all.map(one => one.id === id ? { ...one, ...part } : one)),
    add: () => setList(all => [...all, { id: nextId.current++, name: '', value: '' }]),
    remove: (id: number) => setList(all => all.filter(one => one.id !== id)),
    /** What the server gets, or null when two have the same name. */
    read: () => {
      const env = Object.fromEntries(list.map(({ name, value }) => [name.trim(), value]))
      return Object.keys(env).length < list.length ? null : env
    },
  }
}

export const VariableRows = ({ variables: { list, stored, set, add, remove }, placeholder }: { variables: ReturnType<typeof useVariables>; placeholder: string }) => (
  <>
    {list.map(({ id, name, value }) => (
      <div key={id} className="grid grid-cols-[minmax(0,1fr)_minmax(0,1fr)_2rem] gap-2">
        <input aria-label="Name of the variable" placeholder={placeholder} required autoComplete="off" autoCapitalize="none" spellCheck={false} disabled={value === null}
          className="field h-8 w-full px-3 text-mini" value={name} onChange={e => set(id, { name: e.target.value })} />
        <input aria-label={`Value of ${name || 'the variable'}`} placeholder={value === null ? 'Saved. Type to replace it.' : 'Value'} autoComplete="off" autoCapitalize="none" spellCheck={false}
          className="field h-8 w-full px-3 text-mini" value={value ?? ''} onChange={e => set(id, { value: e.target.value || (stored.includes(name) ? null : '') })} />
        <IconButton label={`Remove ${name || 'the variable'}`} icon={Trash2} onClick={() => remove(id)} />
      </div>
    ))}
    <div><Button onClick={add}>Add variable</Button></div>
  </>
)
