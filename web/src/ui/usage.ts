import { bytes, num } from '../lib.ts'
import { toneOf, type Figure } from './Figures.tsx'

/** A figure for how full or busy something is. `limit` is where it counts as very high. */
export function usage(name: string, percent: number | undefined, detail: string, value?: string, limit = 90): Figure {
  const tone = toneOf(percent ?? 0, limit)
  return {
    name, percent: percent ?? 0, detail, value: percent === undefined ? '–' : value ?? `${num(percent)}%`,
    ...(tone !== 'normal' && { note: { tone, text: tone === 'danger' ? 'Very high' : 'High' } }),
  }
}

/**
 * RAM of the VPS, compared with what it has now. The computer that runs it gives it a little more than it needs, and more when it uses that. So
 * a high share is only worth a word when it cannot grow any further, or did not get more.
 */
export function memoryUsage({ used, total, ceiling, swapUsed }: { used: number; total: number; ceiling: number; swapUsed: number }): Figure {
  const canGrow = ceiling > total * 1.05
  const parts = [`${bytes(used)} / ${bytes(total)}`, canGrow && `at most ${bytes(ceiling)}`, swapUsed >= 100 * 1024 ** 2 && `${bytes(swapUsed)} more on the disk`]
  return usage('RAM', (used / total) * 100, parts.filter(Boolean).join(', '), undefined, canGrow ? 107 : 90)
}
