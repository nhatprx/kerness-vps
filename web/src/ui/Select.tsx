import { ChevronDown } from 'lucide-react'
import type { ComponentProps } from 'react'

type Props = Omit<ComponentProps<'select'>, 'onChange'> & { options: { value: string; name: string }[]; onChange: (value: string) => void }

export function Select({ options, onChange, className = '', ...rest }: Props) {
  return (
    <span className={`relative block ${className}`}>
      <select className="field h-8 w-full appearance-none truncate pr-8 pl-3 text-mini text-text-secondary" onChange={e => onChange(e.target.value)} {...rest}>
        {options.map(({ value, name }) => <option key={value} value={value}>{name}</option>)}
      </select>
      {/* The browser's own arrow sticks to the edge and cannot be moved. */}
      <ChevronDown aria-hidden size={16} className="pointer-events-none absolute top-2 right-2.5 text-text-muted" />
    </span>
  )
}
