import { useState, type ReactNode } from 'react'

interface Series { label: string; values: (number | null)[] }
interface Props {
  name: string
  /** Oldest first, one for each value of every series. */
  times: number[]
  /** One, or two that share the scale. */
  series: Series[]
  /** Top of the scale. Follows the figures when left out. */
  max?: number
  /** The least top of the scale for what is not in bytes. Round numbers are then in tens. */
  least?: number
  /** A number for the whole time. A single line then only has a value of its own under the pointer. */
  headline?: ReactNode
  show: (value: number) => string
  showTime: (time: number) => string
}

const looks = [
  { color: 'text-series-1', dash: undefined, key: 'border-series-1' },
  { color: 'text-series-2', dash: '6 4', key: 'border-dashed border-series-2' },
]

/** A round number at the top of the scale. Byte rates read best on steps of 1024. */
function roundUp(value: number, base: number) {
  let unit = 1
  while (value / unit >= base) unit *= base
  const zeros = 10 ** Math.floor(Math.log10(value / unit))
  return ([1, 2, 5].find(step => step * zeros * unit >= value) ?? 10) * zeros * unit
}

/** Shows the newest values, and any other ones under the pointer or with the arrow keys. */
export function LineChart({ name, times, series, max, least, headline, show, showTime }: Props) {
  const [chosen, setChosen] = useState<number | null>(null)
  const last = times.length - 1
  const newest = times.findLastIndex((_, i) => series.some(({ values }) => values[i] !== null))
  const at = chosen === null ? newest : Math.min(chosen, last)
  const top = max ?? roundUp(Math.max(least ?? 1024, ...series.flatMap(({ values }) => values.map(value => value ?? 0))), least === undefined ? 1024 : 1000)
  const left = (i: number) => (i / Math.max(1, last)) * 100
  const down = (value: number) => 100 - (Math.min(value, top) / top) * 100
  // Where there are no figures the line is cut, never joined. A figure alone is a dot, thanks to the round cap.
  const line = (values: Series['values']) => values.map((value, i) => value === null ? '' : values[i - 1] == null ? `M${left(i)} ${down(value)}h0` : `L${left(i)} ${down(value)}`).join('')
  const textOf = ({ values }: Series) => { const value = values[at]; return value == null ? '–' : show(value) }
  const summary = series.map(one => `${one.label} ${textOf(one)}`).join(', ')

  return (
    <section aria-label={name} className="flex min-h-44 flex-col gap-2 px-4 py-3">
      <div className="flex items-baseline justify-between gap-2">
        <h3 className="text-micro text-text-muted">{name}</h3>
        <p className="flex flex-wrap items-center justify-end gap-x-3 text-micro text-text-muted">
          {chosen !== null && showTime(times[at]!)}
          {series.map((one, i) => (
            <span key={one.label} className="flex items-center gap-2">
              {series.length > 1 && <><i aria-hidden className={`w-5 border-t-2 ${looks[i]!.key}`} />{one.label}</>}
              {(!headline || chosen !== null) && <span className="text-small text-text tabular-nums">{textOf(one)}</span>}
            </span>
          ))}
        </p>
      </div>
      {headline && <p className="flex flex-wrap items-baseline gap-x-2">{headline}</p>}
      <div className="grid min-h-0 flex-1 grid-cols-[4rem_minmax(0,1fr)] grid-rows-[minmax(0,1fr)_auto] gap-x-3 gap-y-1.5 text-micro leading-none text-text-muted">
        <div aria-hidden className="flex flex-col justify-between text-right"><span>{show(top)}</span><span>{show(0)}</span></div>
        <div className="relative border-y border-line has-focus-visible:outline has-focus-visible:outline-focus">
          {newest < 0 && <p className="absolute inset-0 grid place-items-center">No figures for this time range yet</p>}
          <svg aria-hidden viewBox="0 0 100 100" preserveAspectRatio="none" className="absolute inset-0 size-full overflow-visible">
            {series.map(({ label, values }, i) => (
              <path key={label} d={line(values)} fill="none" className={looks[i]!.color} stroke="currentColor" strokeWidth={2} strokeDasharray={looks[i]!.dash}
                strokeLinecap="round" strokeLinejoin="round" vectorEffect="non-scaling-stroke" />
            ))}
          </svg>
          {chosen !== null && <span aria-hidden className="absolute inset-y-0 w-px bg-line-strong" style={{ left: `${left(at)}%` }} />}
          {series.map(({ label, values }, i) => values[at] != null && (
            <span key={label} aria-hidden className={`absolute size-2 -translate-1/2 rounded-full bg-current ring-2 ring-page ${looks[i]!.color}`}
              style={{ left: `${left(at)}%`, top: `${down(values[at])}%` }} />
          ))}
          {newest >= 0 && (
            <input type="range" aria-label={`${name}, point in time`} aria-valuetext={`${summary}, ${showTime(times[at]!)}`} min={0} max={last} value={at}
              onChange={e => setChosen(Number(e.target.value))}
              onPointerMove={e => {
                const box = e.currentTarget.getBoundingClientRect()
                setChosen(Math.min(last, Math.max(0, Math.round(((e.clientX - box.left) / box.width) * last))))
              }}
              onPointerLeave={() => setChosen(null)} onBlur={() => setChosen(null)}
              className="absolute inset-0 size-full cursor-crosshair opacity-0" />
          )}
        </div>
        <div aria-hidden className="col-start-2 flex justify-between"><span>{times.length > 0 && showTime(times[0]!)}</span><span>Now</span></div>
      </div>
    </section>
  )
}
