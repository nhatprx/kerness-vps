import { useState } from 'react'
import { bytes, dateTime, num, usePoll } from '../lib.ts'
import { millis, perSecond, type InnerContainer, type StatsRange, type StatsReport } from '../stats.ts'
import { Figures } from '../ui/Figures.tsx'
import { Loading, Notice } from '../ui/Notice.tsx'
import { Panel } from '../ui/Panel.tsx'
import { Status } from '../ui/Status.tsx'
import { Table } from '../ui/Table.tsx'
import { usage } from '../ui/usage.ts'
import { ChartGrid, Forecasts, HealthStatus, NoData, RangeTabs, Since, StatsChart } from './StatsParts.tsx'

/** How a project does. Everybody who may see the project gets this, so it says nothing about others. */
export function InstanceStats({ project, isOwner }: { project: string; isOwner: boolean }) {
  return <Stats key={project} path={`/projects/${project}`} name={project} isOwner={isOwner} />
}

/** The same for a static site, which has no CPU and RAM of its own. */
export function SiteStats({ site, isOwner }: { site: string; isOwner: boolean }) {
  return <Stats key={site} path={`/sites/${site}`} name={site} isOwner={isOwner} />
}

/** And for a function. */
export function FunctionStats({ name, isOwner }: { name: string; isOwner: boolean }) {
  return <Stats key={name} path={`/functions/${name}`} name={name} isOwner={isOwner} />
}

function Stats({ path, name, isOwner }: { path: string; name: string; isOwner: boolean }) {
  const [range, setRange] = useState<StatsRange>('24h')
  const { data: report, error } = usePoll<StatsReport>(`${path}/stats?range=${range}`, 30_000)
  const summary = report?.summary
  const isProject = summary?.kind === 'project'
  return (
    <>
      <div className="flex shrink-0 flex-wrap items-center justify-between gap-x-3 gap-y-2">
        <div className="flex min-w-0 flex-wrap items-center gap-2 text-mini text-text-secondary">
          {summary && summary.health.state !== 'unknown' && <><HealthStatus health={summary.health} /><span className="min-w-0 wrap-anywhere">{summary.health.reasons.join('. ') || 'It runs, answers, and has room left.'}</span></>}
        </div>
        <RangeTabs range={range} onSelect={setRange} />
      </div>
      {error && report && <Notice tone="danger">{error}</Notice>}
      {!report ? <Loading error={error} /> : report.since === 0 ? <NoData /> : <>
        <Forecasts list={report.summary.forecast} about={`${name} is`} />
        {isProject && <Now report={report} />}
        <Since report={report} />
        <Requests report={report} isOwner={isOwner} />
        <Use report={report} />
      </>}
      {isProject && summary.state === 'running' && <Containers project={name} />}
    </>
  )
}

function Now({ report: { summary: { now, limits, startedAt }, totals } }: { report: StatsReport }) {
  const share = (label: string, used: number | null, limit: number) =>
    usage(label, used === null || limit === 0 ? undefined : (used / limit) * 100, `${used === null ? '' : `${bytes(used)} used, `}at most ${bytes(limit)}`)
  return (
    <>
      <Figures label="What it uses now" figures={[
        usage('CPU', now.cpu ?? undefined, `At most ${limits.cpu} CPU`),
        share('RAM', now.memory, limits.memory), share('Disk', now.disk, limits.disk),
        { name: 'Network receiving', value: now.rx === null ? '–' : perSecond(now.rx), detail: `Sending ${now.tx === null ? '–' : perSecond(now.tx)}` },
      ]} />
      {startedAt > 0 && <p className="shrink-0 text-micro text-text-muted">
        Running since {dateTime(startedAt)}.{(totals.kills.value ?? 0) > 0 && ` Linux ended ${num(totals.kills.value!)} program${totals.kills.value === 1 ? '' : 's'} in it because RAM ran out.`}
      </p>}
    </>
  )
}

const ANSWERS = [[2, 'Answered'], [3, 'Led elsewhere'], [4, 'Not found or refused'], [5, 'Failed'], [0, 'Visitor left before the answer'], [1, 'Other']] as const

function Requests({ report, isOwner }: { report: StatsReport; isOwner: boolean }) {
  const { series, totals, status, ports, summary } = report
  const one = (key: keyof typeof series, label: string) => [{ label, values: series[key] }]
  const all = totals.requests.value ?? 0
  if (all === 0 && !summary.isPublished) {
    return <Notice tone="info">Nothing of it is public, so there are no visitors to count. {summary.kind !== 'project' ? 'Publish it to see them here.' : isOwner ? 'Publish a port or add a domain to see them here.' : ''}</Notice>
  }
  const share = (part: number) => `${num((part / Math.max(1, all)) * 100, 1)}%`
  return (
    <>
      <ChartGrid label="Visitors and requests">
        <StatsChart report={report} name="Requests" series={one('requests', 'Requests')} total={totals.requests} show={value => num(value)} least={5} />
        <StatsChart report={report} name="Visitors, estimated" series={one('visitors', 'Visitors')} total={totals.visitors} show={value => num(value)} least={5} detail="Each counts once a day" />
        <StatsChart report={report} name="Failed requests" series={one('errors', 'Failed')} total={totals.errors} show={value => num(value)} least={5} detail={all > 0 && `${share(totals.errors.value ?? 0)} of all`} />
        <StatsChart report={report} name="Time to answer" series={[{ label: 'On average', values: series.time }, { label: '90% are faster than', values: series.slow }]} total={totals.time} show={millis} least={10}
          detail={totals.slow.value !== null && `90% are faster than ${millis(totals.slow.value)}`} />
        <StatsChart report={report} name="Data to and from visitors" series={one('bytes', 'Data')} total={totals.bytes} show={bytes} />
      </ChartGrid>
      {all > 0 && <div className="grid shrink-0 gap-3 lg:grid-cols-2">
        <Panel title="Answers">
          <ul className="flex flex-col gap-2 text-mini">
            {ANSWERS.filter(([digit]) => status[digit]! > 0).map(([digit, text]) => (
              <li key={digit} className="flex justify-between gap-4"><span className="text-text-secondary">{text}{digit > 0 && <span className="text-text-muted"> ({digit}xx)</span>}</span>
                <span className="tabular-nums">{num(status[digit]!)} <span className="text-text-muted">{share(status[digit]!)}</span></span></li>
            ))}
          </ul>
        </Panel>
        {ports.length > 0 && <Panel title="Ports">
          <ul className="flex flex-col gap-2 text-mini">
            {ports.map(({ port, requests, errors }) => (
              <li key={port} className="flex justify-between gap-4"><span className="text-text-secondary">Port {port}</span>
                <span className="tabular-nums">{num(requests)} <span className="text-text-muted">{errors > 0 ? `${num(errors)} failed` : 'none failed'}</span></span></li>
            ))}
          </ul>
        </Panel>}
      </div>}
      <p className="shrink-0 text-micro text-text-muted">Only what reaches the VPS is counted, not what Cloudflare answers from its cache. No addresses of visitors are stored.</p>
    </>
  )
}

function Use({ report }: { report: StatsReport }) {
  const { series, totals, summary: { kind } } = report
  if (kind === 'site') {
    return <ChartGrid label="Use over time"><StatsChart report={report} name="Disk" series={[{ label: 'Disk', values: series.disk }]} total={totals.disk} show={bytes} /></ChartGrid>
  }
  if (kind === 'function') return null // it only uses something while it runs
  const percent = (value: number) => `${num(value, value < 10 ? 1 : 0)}%`
  return (
    <ChartGrid label="Use over time">
      <StatsChart report={report} name="CPU, of its limit" series={[{ label: 'CPU', values: series.cpu }]} total={totals.cpu} detail="On average" show={percent} max={100} />
      <StatsChart report={report} name="RAM" series={[{ label: 'RAM', values: series.memory }]} total={totals.memory} detail="On average" show={bytes} />
      <StatsChart report={report} name="Disk" series={[{ label: 'Disk', values: series.disk }]} total={totals.disk} show={bytes} />
      <StatsChart report={report} name="Network" series={[{ label: 'Received', values: series.rx }, { label: 'Sent', values: series.tx }]} show={perSecond} />
    </ChartGrid>
  )
}

const RUNS = { running: 'success', restarting: 'warning', dead: 'danger' } as const

/** Asked for apart from the rest, because it takes a few seconds, and Docker may not be there. */
function Containers({ project }: { project: string }) {
  const { data, error } = usePoll<InnerContainer[]>(`/projects/${project}/containers`, 30_000)
  if (error) return <p className="shrink-0 text-micro text-text-muted">The Docker containers in it are not known: {error}</p>
  if (!data || data.length === 0) return null
  return (
    <Table label="Docker containers in it" items={data} idOf={({ name }) => name} empty="" columns={[
      { name: 'Container', show: ({ name }) => name },
      { name: 'Image', show: ({ image }) => image },
      { name: 'State', width: 'w-40', show: ({ state, status }) => <Status tone={RUNS[state as keyof typeof RUNS] ?? 'neutral'}>{status || state}</Status> },
      { name: 'CPU, of one core', width: 'w-32', isNumber: true, show: ({ state, cpu }) => (state === 'running' ? `${num(cpu, 1)}%` : '–') },
      { name: 'RAM', width: 'w-28', isNumber: true, show: ({ state, memory }) => (state === 'running' ? bytes(memory) : '–') },
    ]} />
  )
}
