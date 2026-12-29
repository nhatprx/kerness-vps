import type { ReactNode } from 'react'
import { Status, type Tone } from './Status.tsx'

const fills = { normal: 'bg-text', info: 'bg-info-mark', warning: 'bg-warning-mark', danger: 'bg-danger-mark' }

/** How much of something is used, as a thin bar. The words beside it say the same. */
export function Meter({ label, percent, tone = 'normal' }: { label: string; percent: number; tone?: keyof typeof fills }) {
  const shown = Math.min(100, Math.max(0, percent))
  return (
    <div role="meter" aria-label={label} aria-valuemin={0} aria-valuemax={100} aria-valuenow={Math.round(shown)} className="h-1 overflow-hidden rounded-full bg-track">
      <div className={`h-full rounded-full ${fills[tone]}`} style={{ width: `${shown}%` }} />
    </div>
  )
}

/** High from 15 points under the limit, very high from the limit on. */
export const toneOf = (percent: number, limit = 90): 'normal' | 'warning' | 'danger' => (percent >= limit ? 'danger' : percent >= limit - 15 ? 'warning' : 'normal')

export interface Figure {
  name: string
  value: ReactNode
  detail?: ReactNode
  percent?: number
  /** What stands out about it, in a few words. */
  note?: { tone: Extract<Tone, 'info' | 'warning' | 'danger'>; text: string }
}

/** A row of figures above the rest of a page. */
export function Figures({ label, figures }: { label: string; figures: Figure[] }) {
  return (
    <dl aria-label={label} className="grid shrink-0 grid-cols-2 gap-3 lg:auto-cols-fr lg:grid-flow-col lg:grid-cols-none">
      {figures.map(({ name, value, detail, percent, note }) => (
        <div key={name} className="flex min-w-0 flex-col max-lg:last:odd:col-span-2 rounded-frame border border-line bg-panel px-4 py-3">
          <dt className="flex min-h-4.5 flex-wrap items-center gap-x-2 text-micro text-text-muted">{name}{note && <Status tone={note.tone}>{note.text}</Status>}</dt>
          <dd className="text-title tabular-nums sm:text-display">{value}</dd>
          {(percent !== undefined || detail) && <dd className="mt-auto flex flex-col gap-1.5 pt-1">
            {percent !== undefined && <Meter label={name} percent={percent} tone={note?.tone} />}
            {detail && <span className="text-micro text-text-muted">{detail}</span>}
          </dd>}
        </div>
      ))}
    </dl>
  )
}
