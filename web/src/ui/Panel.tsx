import type { ReactNode } from 'react'

interface Props { title: string; actions?: ReactNode; footer?: ReactNode; className?: string; bodyClass?: string; children: ReactNode }

/** A frame with a title, its content and an optional footer that keeps the buttons at the bottom right. */
export function Panel({ title, actions, footer, className = '', bodyClass = 'p-4', children }: Props) {
  return (
    <section aria-label={title} className={`flex min-w-0 flex-col overflow-hidden rounded-frame border border-line ${className}`}>
      <header className="flex min-h-12 shrink-0 flex-wrap items-center justify-between gap-x-3 gap-y-1 border-b border-line bg-panel px-4 py-1.5">
        <h2 className="text-small">{title}</h2>
        {actions}
      </header>
      <div className={`min-h-0 flex-1 ${bodyClass}`}>{children}</div>
      {footer && <footer className="flex shrink-0 flex-wrap items-center justify-end gap-2 border-t border-line px-4 py-3">{footer}</footer>}
    </section>
  )
}

/** Names and their values. */
export const Facts = ({ facts }: { facts: [string, ReactNode][] }) => (
  <dl className="grid grid-cols-[max-content_1fr] gap-x-6 gap-y-2 text-mini">
    {facts.map(([name, value]) => <div key={name} className="contents"><dt className="text-text-muted">{name}</dt><dd className="min-w-0 wrap-anywhere">{value}</dd></div>)}
  </dl>
)
