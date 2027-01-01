// The five fields of a schedule as people write it: minute, hour, day of the month, month and day of the week.

const MONTHS = ['January', 'February', 'March', 'April', 'May', 'June', 'July', 'August', 'September', 'October', 'November', 'December']
const DAYS = ['Sunday', 'Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday']

interface Field { name: string; from: number; to: number; words?: string[] }
const FIELDS: [Field, Field, Field, Field, Field] = [
  { name: 'minute', from: 0, to: 59 }, { name: 'hour', from: 0, to: 23 }, { name: 'day of the month', from: 1, to: 31 },
  { name: 'month', from: 1, to: 12, words: MONTHS }, { name: 'day of the week', from: 0, to: 7, words: DAYS },
]

export const USUAL_SCHEDULES = [
  { value: '*/5 * * * *', name: 'Every 5 minutes' }, { value: '0 * * * *', name: 'Every hour' }, { value: '0 3 * * *', name: 'Every night at 03:00' },
  { value: '0 8 * * 1-5', name: 'Monday to Friday at 08:00' }, { value: '0 8 * * 1', name: 'Every Monday at 08:00' }, { value: '0 3 1 * *', name: 'On the first of each month' },
]

/** One field: all its values, and how it was written when that can be said in fewer words. */
interface Values { all: number[]; isAny: boolean; step: number }

function read(text: string, { name, from, to, words }: Field): Values {
  const bad = () => new Error(`"${text}" is no ${name}`)
  const valueOf = (word: string) => {
    const named = words?.findIndex(one => one.slice(0, 3).toLowerCase() === word.toLowerCase()) ?? -1
    const value = named >= 0 ? named + from : /^\d{1,2}$/.test(word) ? Number(word) : NaN
    if (!(value >= from && value <= to)) throw bad()
    return value
  }
  const all = new Set<number>()
  for (const part of text.split(',')) {
    const [range = '', step, ...more] = part.split('/')
    if (more.length > 0 || (step !== undefined && !/^[1-9]\d?$/.test(step))) throw bad()
    const [first = '', last, ...rest] = range.split('-')
    if (rest.length > 0) throw bad()
    const start = range === '*' ? from : valueOf(first)
    const end = range === '*' ? to : last !== undefined ? valueOf(last) : step === undefined ? start : to
    if (end < start) throw bad()
    for (let value = start; value <= end; value += Number(step ?? 1)) all.add(to === 7 && value === 7 ? 0 : value) // 7 is Sunday too
  }
  const star = /^\*(?:\/(\d+))?$/.exec(text)
  const step = Number(star?.[1] ?? 1)
  return { all: [...all].sort((a, b) => a - b), isAny: !!star && step === 1, step: star && step > 1 ? step : 0 }
}

const two = (value: number) => String(value).padStart(2, '0')
const listOf = (parts: (string | number)[]) => parts.join(', ').replace(/, ([^,]*)$/, ' and $1')
/** Like "Monday to Friday", or "1, 2 and 5". */
const spanOf = (values: number[], word: (value: number) => string) =>
  values.length > 2 && values.at(-1)! - values[0]! === values.length - 1 ? `${word(values[0]!)} to ${word(values.at(-1)!)}` : listOf(values.map(word))

function timeOf(minute: Values, hour: Values): string {
  const [first] = minute.all
  const isOneMinute = minute.all.length === 1
  if (minute.isAny && hour.isAny) return 'Every minute'
  if (hour.isAny && minute.step && 60 % minute.step === 0) return `Every ${minute.step} minutes`
  if (isOneMinute && hour.isAny) return `Every hour at minute ${first}`
  if (isOneMinute && hour.step && 24 % hour.step === 0) return `Every ${hour.step} hours at minute ${first}`
  if (minute.all.length * hour.all.length <= 6) return `At ${listOf(hour.all.flatMap(h => minute.all.map(m => `${two(h)}:${two(m)}`)))}`
  const minutes = minute.isAny ? 'Every minute' : minute.step && 60 % minute.step === 0 ? `Every ${minute.step} minutes` : `At minute ${spanOf(minute.all, String)}`
  return hour.isAny ? `${minutes} of every hour` : `${minutes}, in the hours ${spanOf(hour.all, h => two(h))}`
}

/** What a schedule means, such as "At 08:00, Monday to Friday". It throws an error with what is wrong. */
export function describeCron(cron: string): string {
  const parts = cron.trim().split(/\s+/)
  if (parts.length !== 5) throw new Error('It needs five parts: minute, hour, day of the month, month and day of the week')
  const [minute, hour, day, month, weekday] = FIELDS.map((field, i) => read(parts[i]!, field)) as [Values, Values, Values, Values, Values]
  const isEveryWeekday = weekday.all.length === 7
  const days = [
    ...(day.isAny ? [] : [`on day ${spanOf(day.all, String)} of the month`]),
    ...(isEveryWeekday ? [] : [spanOf(weekday.all, value => DAYS[value]!)]),
  ]
  const text = timeOf(minute, hour)
  // With both, each of the two is enough. That is how all programs for schedules do it.
  const when = days.length > 0 ? days.join(', and also each ') : text.startsWith('At ') && !text.startsWith('At minute') ? 'every day' : ''
  return [text, when, month.isAny ? '' : `in ${spanOf(month.all, value => MONTHS[value - 1]!)}`].filter(Boolean).join(', ')
}

/** The same, or what is wrong, for a place that shows one of the two. */
export function lookAtCron(cron: string): { text: string; error: string } {
  try { return { text: describeCron(cron), error: '' } } catch (e) { return { text: '', error: (e as Error).message } }
}

export const isZone = (zone: string) => { try { new Intl.DateTimeFormat('en', { timeZone: zone }); return zone !== '' } catch { return false } }
export const ownZone = () => new Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC'
