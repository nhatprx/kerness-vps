import type { LucideIcon } from 'lucide-react'
import type { ComponentProps } from 'react'

type Props = Omit<ComponentProps<'button'>, 'children' | 'aria-label'> & {
  /** What it does, for screen readers and as the tooltip. */
  label: string
  icon: LucideIcon
}

export function IconButton({ label, icon: Icon, className = '', ...rest }: Props) {
  return (
    <button type="button" aria-label={label} title={label} {...rest}
      className={`flex size-8 shrink-0 items-center justify-center rounded-control text-text-muted transition-colors not-disabled:hover:bg-control-hover
        not-disabled:hover:text-text disabled:opacity-40 ${className}`}>
      <Icon aria-hidden size={16} />
    </button>
  )
}
