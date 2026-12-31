import { Trash2 } from 'lucide-react'
import { useRef, useState } from 'react'
import { Button } from '../ui/Button.tsx'
import { IconButton } from '../ui/IconButton.tsx'
import { LabelledField } from '../ui/LabelledField.tsx'
import { parseEnv } from './env.ts'

/** `value` is null for a stored one that stays as it is. One that `isSuggested` is left out while it is empty. */
interface Variable { id: number; name: string; value: string | null; isSuggested?: boolean }

/** The variables in a form. `stored` are the names of those that the VPS has. It never sends their values, and the browser keeps none. */
export function useVariables(stored: string[] = []) {
  const [list, setList] = useState<Variable[]>(() => stored.map((name, id) => ({ id, name, value: null })))
  const nextId = useRef(list.length)
  return {
    list, stored,
    set: (id: number, part: Partial<Variable>) => setList(all => all.map(one => one.id === id ? { ...one, ...part } : one)),
    add: () => setList(all => [...all, { id: nextId.current++, name: '', value: '' }]),
    remove: (id: number) => setList(all => all.filter(one => one.id !== id)),
    /** Takes over what a .env file says. A name that is there already gets the new value. */
    merge: (more: { name: string; value: string }[]) => {
      const fresh = more.map(one => ({ ...one, id: nextId.current++ }))
      setList(all => [
        // An empty row was only there to paste into.
        ...all.filter(({ name, value }) => name !== '' || value).map(one => { const now = fresh.find(({ name }) => name === one.name.trim()); return now ? { ...one, value: now.value, isSuggested: false } : one }),
        ...fresh.filter(({ name }) => !all.some(one => one.name.trim() === name)),
      ])
    },
    /** Names that the code asks for, in place of those that were suggested before. */
    suggest: (names: string[]) => {
      const fresh = names.map(name => ({ id: nextId.current++, name, value: '', isSuggested: true }))
      setList(all => {
        const kept = all.filter(({ isSuggested, value }) => !isSuggested || value)
        return [...kept, ...fresh.filter(({ name }) => !kept.some(one => one.name.trim() === name))]
      })
    },
    /** What the server gets, or null when two have the same name. */
    read: () => {
      const used = list.filter(({ isSuggested, value }) => !isSuggested || value)
      const env = Object.fromEntries(used.map(({ name, value }) => [name.trim(), value]))
      return Object.keys(env).length < used.length ? null : env
    },
  }
}

export function VariableRows({ variables: { list, stored, set, add, remove, merge }, placeholder }: { variables: ReturnType<typeof useVariables>; placeholder: string }) {
  /** What was pasted, or null while there is no place for it. */
  const [text, setText] = useState<string | null>(null)
  const pasted = text === null ? [] : parseEnv(text)
  return (
    <>
      {list.map(({ id, name, value, isSuggested }) => (
        <div key={id} className="grid grid-cols-[minmax(0,1fr)_minmax(0,1fr)_2rem] gap-2">
          <input aria-label="Name of the variable" placeholder={placeholder} required autoComplete="off" autoCapitalize="none" spellCheck={false} disabled={value === null}
            className="field h-8 w-full px-3 text-mini" value={name} onChange={e => set(id, { name: e.target.value })}
            onPaste={e => {
              // A whole file can be pasted here too. Anything else is just a name.
              const found = parseEnv(e.clipboardData.getData('text'))
              if (found.length > 0) { e.preventDefault(); merge(found) }
            }} />
          <input aria-label={`Value of ${name || 'the variable'}`} placeholder={value === null ? 'Saved. Type to replace it.' : isSuggested ? 'Left out while empty' : 'Value'} autoComplete="off" autoCapitalize="none" spellCheck={false}
            className="field h-8 w-full px-3 text-mini" value={value ?? ''} onChange={e => set(id, { value: e.target.value || (stored.includes(name) ? null : '') })} />
          <IconButton label={`Remove ${name || 'the variable'}`} icon={Trash2} onClick={() => remove(id)} />
        </div>
      ))}
      {text !== null && <LabelledField label="Text of the .env file" rows={6} placeholder={'API_KEY=…\nLOG_LEVEL=info'} autoComplete="off" autoCapitalize="none" spellCheck={false} className="font-mono" autoFocus
        value={text} onChange={e => setText(e.target.value)} hint={text.trim() && pasted.length === 0 ? 'There is no line like NAME=value in it.' : 'Lines like NAME=value. The values go to the VPS only when you save.'} />}
      <div className="flex flex-wrap gap-2">
        {text === null
          ? <><Button onClick={add}>Add variable</Button><Button onClick={() => setText('')}>Paste a .env file</Button></>
          : <><Button disabled={pasted.length === 0} onClick={() => { merge(pasted); setText(null) }}>{pasted.length > 0 ? `Take ${pasted.length} variable${pasted.length === 1 ? '' : 's'}` : 'Take the variables'}</Button><Button onClick={() => setText(null)}>Close</Button></>}
      </div>
    </>
  )
}
