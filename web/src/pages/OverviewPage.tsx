import { useEffect, useState } from 'react'
import { bytes, dateTime, duration, num, usePoll } from '../lib.ts'
import { perSecond, type StatsRange, type VpsStatsReport } from '../stats.ts'
import type { GuestMetrics, SiteStatus, Snapshot } from '../types.ts'
import { Figures } from '../ui/Figures.tsx'
import { Notice } from '../ui/Notice.tsx'
import { Panel } from '../ui/Panel.tsx'
import { Status } from '../ui/Status.tsx'
import { memoryUsage, usage } from '../ui/usage.ts'
import { MachineFigures } from './MachineFigures.tsx'
import { Forecasts, RangeTabs, StatsChart } from './StatsParts.tsx'

export function OverviewPage({ snap: { guest, guestError, machine, activeAlerts, sites, newVersion } }: { snap: Snapshot }) {
  const [range, setRange] = useState<StatsRange>('1h')
  const { data, error } = usePoll<VpsStatsReport>(`/stats?range=${range}`, 30_000)
  // Kept while another time range is on its way, so that nothing on the page moves.
  const [report, setReport] = useState(data)
  useEffect(() => { if (data) setReport(data) }, [data])
  return (
    <>
      <div className="flex shrink-0 flex-wrap items-center justify-between gap-x-4 gap-y-1 text-mini text-text-secondary">
      <p>
        {guest ? [guest.os, `${guest.cores} CPU`, `${guest.memCeiling > guest.memTotal ? 'at most ' : ''}${bytes(Math.max(guest.memTotal, guest.memCeiling))} RAM`, `running for ${duration(guest.uptimeSec)}`].join(' · ') : guestError ? 'No figures from the VPS yet' : 'Loading figures from the VPS…'}
      </p>
      <a href="#settings/resources" className="text-text underline underline-offset-2">VPS resources</a>
      </div>
      {newVersion && <Notice tone="info">Version {newVersion} is available. <a href="#settings" className="underline underline-offset-2">See what is new</a></Notice>}
      {guestError && <Notice tone="warning">Could not get figures from inside the VPS. {guestError}</Notice>}
      {activeAlerts.map(alert => <Notice key={alert} tone="danger">{alert}</Notice>)}
      {report && <Forecasts list={report.vps.forecast} about="The VPS is" />}
      <Usage guest={guest} />
      {machine ? <MachineFigures machine={machine} /> : guest && <p className="shrink-0 text-mini text-text-muted">The computer that runs the VPS is not connected, so its figures are missing. <a href="#settings/resources" className="text-text underline underline-offset-2">Look at VPS resources</a></p>}
      <div className="grid shrink-0 gap-3 lg:min-h-110 lg:flex-1 lg:grid-cols-10">
        <History report={report} error={error} range={range} onSelect={setRange} />
        <Sites sites={sites} />
      </div>
    </>
  )
}

function Usage({ guest: g }: { guest: GuestMetrics | null }) {
  return (
    <Figures label="Resources the VPS is using" figures={[
      usage('CPU', g?.cpu, g ? `Load ${g.load.map(l => num(l, 2)).join(' · ')}` : ' '),
      g ? memoryUsage({ used: g.memUsed, total: g.memTotal, ceiling: g.memCeiling, swapUsed: g.swapUsed }) : usage('RAM', undefined, ' '),
      usage('Disk', g ? (g.diskUsed / g.diskTotal) * 100 : undefined, g ? `${bytes(g.diskUsed, 0)} / ${bytes(g.diskTotal, 0)}` : ' '),
      { name: 'Network receiving', value: g ? `${bytes(g.rx)}/s` : '–', detail: `Sending ${g ? `${bytes(g.tx)}/s` : '–'}` },
    ]} />
  )
}

interface HistoryProps { report: VpsStatsReport | null; error: string | null; range: StatsRange; onSelect: (range: StatsRange) => void }

/** What the VPS has used. */
function History({ report, error, range, onSelect }: HistoryProps) {
  const isShort = !!report && report.since > report.start + report.step
  return (
    <Panel title="History" className="lg:col-span-7" actions={<RangeTabs range={range} onSelect={onSelect} />} bodyClass="flex flex-col">
      {error && <p role="alert" className="border-b border-line px-4 py-3 text-mini text-danger">{error}</p>}
      {report ? <Charts report={report} /> : !error && <p className="p-4 text-mini text-text-muted">Loading…</p>}
      {isShort && <p className="border-t border-line px-4 py-2 text-micro text-text-muted">There are figures since {dateTime(report.since)}.</p>}
    </Panel>
  )
}

function Charts({ report }: { report: VpsStatsReport }) {
  const { series, vps: { now } } = report
  return (
    <div className="grid min-h-0 flex-1 auto-rows-fr gap-px bg-line *:bg-page md:grid-cols-2 md:*:last:odd:col-span-2">
      <StatsChart report={report} name="CPU" series={[{ label: 'CPU', values: series.cpu }]} show={value => `${num(value, value < 10 ? 1 : 0)}%`} max={100} />
      <StatsChart report={report} name="RAM" series={[{ label: 'Used', values: series.memory }, { label: 'What it had', values: series.room }]} show={bytes} />
      <StatsChart report={report} name="Network" series={[{ label: 'Received', values: series.rx }, { label: 'Sent', values: series.tx }]} show={perSecond} />
      <StatsChart report={report} name="Disk" series={[{ label: 'All', values: series.disk }, { label: 'Instances', values: series.pool }]} show={bytes} />
      {now.swapTotal > 0 && <StatsChart report={report} name="Swap, on the disk" series={[{ label: 'Swap', values: series.swap }]} show={bytes} max={now.swapTotal} />}
    </div>
  )
}

function Sites({ sites }: { sites: SiteStatus[] }) {
  return (
    <Panel title="Watched websites" className="lg:col-span-3" bodyClass="overflow-y-auto">
      {sites.length === 0
        ? <p className="p-4 text-mini text-text-muted">Add website addresses in <a href="#settings" className="text-text underline underline-offset-4">Settings</a> to get an alert when a website cannot be reached.</p>
        : <ul className="divide-y divide-line text-mini">{sites.map(({ url, ok, latencyMs, status, error }) => (
          <li key={url} className="flex flex-col gap-1 px-4 py-3">
            <span title={url} className="truncate">{url.replace(/^https?:\/\//, '')}</span>
            <span className="flex flex-wrap items-center gap-2 text-micro text-text-muted">
              <Status tone={ok === null ? 'neutral' : ok ? 'success' : 'danger'}>{ok === null ? 'Checking' : ok ? 'Reachable' : 'Not reachable'}</Status>
              <span className="min-w-0 wrap-anywhere">{ok ? `${latencyMs} ms` : error ?? (status && `Error code ${status}`)}</span>
            </span>
          </li>
        ))}</ul>}
    </Panel>
  )
}
