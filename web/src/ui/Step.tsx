import type { ReactNode } from 'react'

/** One of several things to do in their order, in an `<ol>`. */
export const Step = ({ number, children }: { number: number; children: ReactNode }) => (
  <li className="flex gap-3">
    <span aria-hidden className="flex size-5 shrink-0 items-center justify-center rounded-full border border-line-strong text-micro text-text tabular-nums">{number}</span>
    <div className="min-w-0 flex-1">{children}</div>
  </li>
)
