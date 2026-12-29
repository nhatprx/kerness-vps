import { useId, type ComponentProps, type ReactNode } from 'react'
import { Select } from './Select.tsx'

const label = 'mb-1.5 block text-mini leading-4.5 text-text-secondary'
const look = 'field w-full px-3 text-mini'

type Props = { label: string; hint?: ReactNode } & (({ rows?: never } & ComponentProps<'input'>) | ({ rows: number } & ComponentProps<'textarea'>))

/** An input with its label above and an optional hint under it. With `rows` it holds several lines. */
export function LabelledField({ label: name, hint, className = '', ...rest }: Props) {
  const id = useId()
  const hintId = hint ? `${id}-hint` : undefined
  return (
    <div className={`min-w-0 ${className}`}>
      <label htmlFor={id} className={label}>{name}</label>
      {rest.rows === undefined
        ? <input id={id} aria-describedby={hintId} className={`h-8 ${look}`} {...rest} />
        : <textarea id={id} aria-describedby={hintId} className={`block resize-none py-2 ${look}`} {...rest} />}
      {hint && <p id={hintId} className="mt-1.5 text-micro text-text-muted">{hint}</p>}
    </div>
  )
}

type SelectProps = { label: string; options: { value: string; name: string }[]; value: string; onChange: (value: string) => void }

export function LabelledSelect({ label: name, ...rest }: SelectProps) {
  const id = useId()
  return <div className="min-w-0"><label htmlFor={id} className={label}>{name}</label><Select id={id} {...rest} /></div>
}
