import { useState } from 'react'
import { bytes, num, usePoll } from '../lib.ts'
import { perSecond, untilFull, type StatsRange, type VpsStatsReport } from '../stats.ts'
import { Figures } from '../ui/Figures.tsx'
import { Loading, Notice } from '../ui/Notice.tsx'
import { Table, TwoLines } from '../ui/Table.tsx'
import { memoryUsage, usage } from '../ui/usage.ts'
import { ChartGrid, Forecasts, HealthStatus, NoData, RangeTabs, Since, StatsChart } from './StatsParts.tsx'

type Row = VpsStatsReport['instances'][number]
/** The worst first. */
const BY_HEALTH = ['no answer', 'trouble', 'unknown', 'good', 'stopped']
const soonest = ({ forecast }: Row) => forecast.length > 0 ? forecast.reduce((a, b) => (b.at < a.at ? b : a)) : null

/** The VPS and all that runs on it, only for the owner. */
export function VpsStats() {
  const [range, setRange] = useState<StatsRange>('24h')
  const { data: report, error } = usePoll<VpsStatsReport>(`/stats?range=${range}`, 30_000)
  return (
    <>
      <div className="flex shrink-0 flex-wrap items-center justify-between gap-x-3 gap-y-2">
        <p className="max-w-180 text-mini text-text-secondary">What the VPS and all instances really use. The limits of instances are the most that they can take, and may be more than there is.</p>
        <RangeTabs range={range} onSelect={setRange} />
      </div>
      {error && report && <Notice tone="danger">{error}</Notice>}
      {!report ? <Loading error={error} /> : report.since === 0 ? <NoData /> : <>
        <Forecasts list={report.vps.forecast} about="The VPS is" />
        <Now report={report} />
        <Since report={report} />
        <Charts report={report} />
        <Instances rows={report.instances} />
      </>}
    </>
  )
}

function Now({ report: { vps: { now } } }: { report: VpsStatsReport }) {
  const share = (name: string, used: number, total: number, more = '') => usage(name, total > 0 ? (used / total) * 100 : undefined, `${bytes(used)} / ${bytes(total)}${more}`)
  return (
    <Figures label="What the VPS uses now" figures={[
      usage('CPU', now.cpu, 'Of all cores'),
      memoryUsage({ used: now.memory, total: now.memoryTotal, ceiling: now.memoryCeiling, swapUsed: now.swap }),
      share('Disk', now.disk, now.diskTotal),
      ...(now.poolTotal > 0 ? [share('Disk of instances', now.pool, now.poolTotal)] : []),
    ]} />
  )
}

function Charts({ report }: { report: VpsStatsReport }) {
  const { series, vps: { now } } = report
  return (
    <ChartGrid label="Use over time">
      <StatsChart report={report} name="CPU" series={[{ label: 'CPU', values: series.cpu }]} show={value => `${num(value, value < 10 ? 1 : 0)}%`} max={100} />
      <StatsChart report={report} name="RAM" series={[{ label: 'Used', values: series.memory }, { label: 'What it had', values: series.room }]} show={bytes} />
      {now.swapTotal > 0 && <StatsChart report={report} name="Swap, on the disk" series={[{ label: 'Swap', values: series.swap }]} show={bytes} max={now.swapTotal} />}
      <StatsChart report={report} name="Disk" series={[{ label: 'All', values: series.disk }, { label: 'Instances', values: series.pool }]} show={bytes} />
      <StatsChart report={report} name="Network" series={[{ label: 'Received', values: series.rx }, { label: 'Sent', values: series.tx }]} show={perSecond} />
    </ChartGrid>
  )
}

function Instances({ rows }: { rows: Row[] }) {
  const used = (value: number | null, limit: number) => value === null ? '–' : limit > 0 ? <span title={`${bytes(value)} used, at most ${bytes(limit)}`}>{bytes(value)} <span className="text-text-muted">{num((value / limit) * 100)}%</span></span> : bytes(value)
  return (
    <Table label="Instances" items={rows} idOf={({ kind, name }) => `${kind} ${name}`} nameOf={({ name }) => name} isPaged empty="No instances yet" columns={[
      { name: 'Instance', sortBy: ({ name }) => name, show: ({ kind, name, owner }) => (
        <TwoLines main={<a href={`#${kind}s/${name}/stats`} className="underline decoration-line-strong underline-offset-2 hover:decoration-current">{name}</a>} sub={`${kind === 'site' ? 'Site' : kind === 'function' ? 'Function' : 'Instance'} of ${owner}`} />
      ) },
      { name: 'Health', width: 'w-28', sortBy: ({ health }) => BY_HEALTH.indexOf(health.state), show: ({ health }) => <span title={health.reasons.join('. ') || undefined}><HealthStatus health={health} /></span> },
      { name: 'CPU', width: 'w-20', isNumber: true, sortBy: ({ now }) => now.cpu, show: ({ now }) => (now.cpu === null ? '–' : `${num(now.cpu, now.cpu < 10 ? 1 : 0)}%`) },
      { name: 'RAM used', width: 'w-32', isNumber: true, sortBy: ({ now }) => now.memory, show: ({ now, limits }) => used(now.memory, limits.memory) },
      { name: 'Disk used', width: 'w-32', isNumber: true, sortBy: ({ now }) => now.disk, show: ({ now, limits }) => used(now.disk, limits.disk) },
      { name: 'Requests in 24 h', width: 'w-34', isNumber: true, sortBy: ({ requests }) => requests, show: ({ requests, errors }) => <>{num(requests)}{errors > 0 && <span className="text-text-muted"> {num(errors)} failed</span>}</> },
      { name: 'May run out', width: 'w-44', sortBy: row => soonest(row)?.at ?? null, show: row => {
        const first = soonest(row)
        return first ? `${first.what === 'memory' ? 'RAM' : 'Disk'} ${untilFull(first.at)}` : '–'
      } },
    ]} />
  )
}
