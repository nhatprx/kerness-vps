import type { ReactNode } from 'react'

export type Tone = 'neutral' | 'info' | 'success' | 'warning' | 'danger'

const chips: Record<Tone, string> = {
  neutral: 'border-line bg-neutral-soft text-text-secondary',
  info: 'border-info-line bg-info-soft text-info',
  success: 'border-success-line bg-success-soft text-success',
  warning: 'border-warning-line bg-warning-soft text-warning',
  danger: 'border-danger-line bg-danger-soft text-danger',
}
const dots: Record<Tone, string> = {
  neutral: 'bg-text-muted', info: 'bg-info-mark', success: 'bg-success-mark', warning: 'bg-warning-mark', danger: 'bg-danger-mark',
}

/** The state of one thing. The words say it, and the color only helps to find it. */
export const Status = ({ tone, children }: { tone: Tone; children: ReactNode }) => (
  <span title={typeof children === 'string' ? children : undefined}
    className={`inline-block h-4.5 max-w-full truncate rounded-check border px-1.5 align-middle text-micro leading-4 ${chips[tone]}`}>{children}</span>
)

/** The same as quiet text after a dot, where a chip would be too loud. */
export const DotStatus = ({ tone, children }: { tone: Tone; children: ReactNode }) => (
  <span className="flex min-w-0 items-center gap-1.5 text-micro text-text-muted">
    <span aria-hidden className={`size-1.5 shrink-0 rounded-full ${dots[tone]}`} />
    <span className="truncate">{children}</span>
  </span>
)
