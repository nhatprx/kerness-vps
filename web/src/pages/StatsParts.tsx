import type { ReactNode } from 'react'
import { dateTime, time } from '../lib.ts'
import { changeOf, forecastText, HEALTH, RANGES, timesOf, type Forecast, type Health, type StatsRange, type StatsReport, type StatsSeries, type StatsTotal, type VpsStatsReport } from '../stats.ts'
import { LineChart } from '../ui/LineChart.tsx'
import { Notice } from '../ui/Notice.tsx'
import { Status } from '../ui/Status.tsx'
import { Tabs } from '../ui/Tabs.tsx'

export const RangeTabs = ({ range, onSelect }: { range: StatsRange; onSelect: (range: StatsRange) => void }) => <Tabs label="Time range" tabs={RANGES} active={range} onSelect={onSelect} />

export const HealthStatus = ({ health: { state } }: { health: Health }) => <Status tone={HEALTH[state].tone}>{HEALTH[state].text}</Status>

/** One per thing that runs out. `about` is how the notice begins. */
export function Forecasts({ list, about }: { list: Forecast[]; about: string }) {
  return list.map(one => (
    <Notice key={one.what} tone="warning">
      {about} {forecastText(one).replace(/^E/, 'e')}{' '}
      {one.fastest && <>The use of <a href={`#${one.fastest.kind}s/${one.fastest.name}/stats`} className="underline underline-offset-2">{one.fastest.name}</a> grows most. </>}
      This is an estimate from how the use has grown until now.
    </Notice>
  ))
}

export const NoData = () => (
  <div className="flex flex-col items-center gap-2 rounded-frame border border-line px-4 py-10 text-center text-mini text-text-muted">
    <p className="text-small text-text">No data yet</p>
    <p>The first figures are here a minute or two after the start.</p>
  </div>
)

/** For when figures do not go back as far as the chosen time. */
export const Since = ({ report: { since, start, step } }: { report: StatsReport | VpsStatsReport }) =>
  since > start + step ? <p className="shrink-0 text-micro text-text-muted">There are figures since {dateTime(since)}.</p> : null

/** Charts side by side in one frame, with lines between them. */
export const ChartGrid = ({ label, children }: { label: string; children: ReactNode }) => (
  <section aria-label={label} className="grid shrink-0 gap-px overflow-hidden rounded-frame border border-line bg-line *:bg-page md:grid-cols-2 md:*:last:odd:col-span-2">{children}</section>
)

interface ChartProps {
  report: StatsReport | VpsStatsReport
  name: string
  series: { label: string; values: StatsSeries }[]
  show: (value: number) => string
  /** The one number for the whole time. */
  total?: StatsTotal
  detail?: ReactNode
  max?: number
  /** The least top of the scale, for what is counted in tens and not in 1024. */
  least?: number
}

/** A number for the chosen time, how it changed, and its course. */
export function StatsChart({ report, name, series, show, total, detail, max, least }: ChartProps) {
  const change = total && changeOf(total)
  const { before } = RANGES.find(({ id }) => id === report.range)!
  return (
    <LineChart name={name} times={timesOf(report, series[0]!.values.length)} showTime={report.range === '1h' ? time : dateTime} series={series} show={show} max={max} least={least}
      headline={total && <>
        <span className="text-title tabular-nums">{total.value === null ? '–' : show(total.value)}</span>
        {(change || detail) && <span className="text-micro text-text-muted">{[change && `${change} ${before}`].filter(Boolean)}{change && detail ? '. ' : ''}{detail}</span>}
      </>} />
  )
}
