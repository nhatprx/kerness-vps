import { bytes, dateTime, duration, num } from './lib.ts'

// The JSON of the statistics. The Go structs in internal/stats are the source.

export type StatsRange = '1h' | '24h' | '7d' | '30d'
/** One value for each step, the oldest first, and null where nothing is known. */
export type StatsSeries = (number | null)[]

interface Span {
  range: StatsRange
  start: number
  step: number
  /** When the first figures are from, or 0 when there are none. */
  since: number
}
/** `before` is the time of the same length before this one. null when that is not completely known. */
export interface StatsTotal { value: number | null; before: number | null }

export interface Forecast { what: 'memory' | 'disk'; at: number; /** The instance that grows most. Only for the VPS. */ fastest?: { kind: 'project' | 'site' | 'function'; name: string } }
export interface Health { state: 'good' | 'trouble' | 'no answer' | 'stopped' | 'unknown'; reasons: string[] }

/** How an instance is now. The limits of a site are 0, and its CPU and RAM are null, because all sites share one web server. The same goes for a function. */
export interface InstanceSummary {
  kind: 'project' | 'site' | 'function'
  name: string
  state: string
  isPublished: boolean
  startedAt: number
  limits: { cpu: number; memory: number; disk: number }
  /** `cpu` is in percent of the limit, `rx` and `tx` are per second. */
  now: { cpu: number | null; memory: number | null; disk: number | null; rx: number | null; tx: number | null }
  health: Health
  forecast: Forecast[]
  /** Of the last 24 hours. The visitors are an estimate. */
  requests: number
  errors: number
  visitors: number
}

/** What the list of instances gets for each one that the person may see. */
export type InstanceHealth = Pick<InstanceSummary, 'kind' | 'name' | 'health' | 'forecast' | 'requests' | 'errors' | 'visitors'>

export type UsageKey = 'cpu' | 'memory' | 'disk' | 'rx' | 'tx'
/** `time` is the mean, and `slow` is what 90% of the requests stay below, in milliseconds. */
export type VisitKey = 'requests' | 'visitors' | 'errors' | 'bytes' | 'time' | 'slow'

export interface StatsReport extends Span {
  series: Record<UsageKey | VisitKey, StatsSeries>
  totals: Record<UsageKey | VisitKey | 'kills', StatsTotal>
  /** Requests by the first digit of the answer, and at 0 those without one. */
  status: number[]
  ports: { port: number; requests: number; errors: number }[]
  summary: InstanceSummary
}

export interface VpsStatsReport extends Span {
  /** `room` is the RAM that the VPS had. */
  series: Record<UsageKey | 'swap' | 'room' | 'pool', StatsSeries>
  vps: {
    now: {
      cpu: number; memory: number; memoryTotal: number; memoryCeiling: number; swap: number; swapTotal: number
      disk: number; diskTotal: number; pool: number; poolTotal: number; rx: number; tx: number
    }
    forecast: Forecast[]
  }
  instances: (InstanceSummary & { /** The name of a person. */ owner: string })[]
}

/** A Docker container in a project. `cpu` is in percent of one core. */
export interface InnerContainer { name: string; image: string; state: string; status: string; cpu: number; memory: number }

export const RANGES: { id: StatsRange; name: string; before: string }[] = [
  { id: '1h', name: '1 hour', before: 'the hour before' }, { id: '24h', name: '24 hours', before: 'the 24 hours before' },
  { id: '7d', name: '7 days', before: 'the 7 days before' }, { id: '30d', name: '30 days', before: 'the 30 days before' },
]

export const timesOf = ({ start, step }: Span, length: number) => Array.from({ length }, (_, i) => start + i * step)

/** Compares with the time before, in words. */
export function changeOf({ value, before }: StatsTotal): string | null {
  if (value === null || before === null) return null
  if (before === 0) return value === 0 ? 'Same as' : 'None in'
  const change = Math.round((value / before - 1) * 100)
  if (change === 0) return 'Same as'
  if (change >= 200) return `${num(value / before, 1)} times`
  return `${num(Math.abs(change))}% ${change > 0 ? 'more' : 'less'} than`
}

export const millis = (value: number) => (value < 1000 ? `${num(value, value < 10 ? 1 : 0)} ms` : `${num(value / 1000, 1)} s`)
export const perSecond = (value: number) => `${bytes(value)}/s`

const NAMES = { memory: 'RAM', disk: 'disk' } as const
/** When something runs out, as roughly as an estimate should sound. */
export function untilFull(at: number, now = Date.now()): string {
  const hours = (at - now) / 3_600_000
  if (hours < 1) return 'within an hour'
  if (hours < 48) return `in about ${duration(Math.round(hours) * 3600).replace(/ 0 (hour|minute)s$/, '')}`
  return `in about ${Math.round(hours / 24)} days`
}
export const forecastText = ({ what, at }: Forecast) => `Expected to run out of ${NAMES[what]} ${untilFull(at)}, around ${dateTime(at)}.`

export const HEALTH = {
  good: { tone: 'success', text: 'Healthy' },
  trouble: { tone: 'warning', text: 'Trouble' },
  'no answer': { tone: 'danger', text: 'No answer' },
  stopped: { tone: 'neutral', text: 'Stopped' },
  unknown: { tone: 'neutral', text: 'Not known' },
} as const
