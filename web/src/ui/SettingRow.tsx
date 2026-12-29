import { useId, type ComponentProps, type ReactNode } from 'react'

type Props = Omit<ComponentProps<'input'>, 'onChange'> & { label: string; hint?: ReactNode; unit?: string; onChange: (value: string) => void }

/** One setting: its name and hint at the left, a narrow field with its unit at the right. */
export function SettingRow({ label, hint, unit, onChange, ...rest }: Props) {
  const id = useId()
  return (
    <div className="grid grid-cols-[minmax(0,1fr)_8.5rem] items-start gap-x-4">
      <div>
        <label htmlFor={id} className="flex min-h-8 items-center text-mini text-text">{label}</label>
        {hint && <p id={`${id}-hint`} className="-mt-1 text-micro text-text-muted">{hint}</p>}
      </div>
      <span className="flex items-center gap-2">
        <input id={id} aria-describedby={hint ? `${id}-hint` : undefined} onChange={e => onChange(e.target.value)}
          className="field h-8 w-full min-w-0 px-3 text-right text-mini tabular-nums" {...rest} />
        {unit && <span aria-hidden className="w-8 shrink-0 text-mini text-text-muted">{unit}</span>}
      </span>
    </div>
  )
}
