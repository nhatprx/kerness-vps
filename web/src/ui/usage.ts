import { num } from '../lib.ts'
import { toneOf, type Figure } from './Figures.tsx'

/** A figure for how full or busy something is. `limit` is where it counts as very high. */
export function usage(name: string, percent: number | undefined, detail: string, value?: string, limit = 90): Figure {
  const tone = toneOf(percent ?? 0, limit)
  return {
    name, percent: percent ?? 0, detail, value: percent === undefined ? '–' : value ?? `${num(percent)}%`,
    ...(tone !== 'normal' && { note: { tone, text: tone === 'danger' ? 'Very high' : 'High' } }),
  }
}
