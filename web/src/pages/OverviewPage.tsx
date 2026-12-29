import { useState } from 'react'
import { api, bytes, dateTime, duration, num, time, usePoll } from '../lib.ts'
import type { GuestMetrics, HistoryPoint, HistoryRange, PowerAction, SiteStatus, Snapshot } from '../types.ts'
import { Button } from '../ui/Button.tsx'
import { ConfirmModal, type Confirmation } from '../ui/ConfirmModal.tsx'
import { Figures } from '../ui/Figures.tsx'
import { LineChart } from '../ui/LineChart.tsx'
import { Notice } from '../ui/Notice.tsx'
import { Panel } from '../ui/Panel.tsx'
import { Status } from '../ui/Status.tsx'
import { Tabs } from '../ui/Tabs.tsx'
import { usage } from '../ui/usage.ts'
import { MachineFigures } from './MachineFigures.tsx'

export function OverviewPage({ snap: { vmName, guest, guestError, machine, activeAlerts, sites, newVersion } }: { snap: Snapshot }) {
  return (
    <>
      <div className="flex shrink-0 flex-wrap items-center justify-between gap-2">
        <p className="text-mini text-text-secondary">
          {guest ? [guest.os, `${guest.cores} CPU`, `${bytes(guest.memTotal)} RAM`, `running for ${duration(guest.uptimeSec)}`].join(' · ') : guestError ? 'No figures from the VPS yet' : 'Loading figures from the VPS…'}
        </p>
        <PowerButtons vpsName={vmName} />
      </div>
      {newVersion && <Notice tone="info">Version {newVersion} is available. <a href="#settings" className="underline underline-offset-2">See what is new</a></Notice>}
      {guestError && <Notice tone="warning">Could not get figures from inside the VPS. {guestError}</Notice>}
      {activeAlerts.map(alert => <Notice key={alert} tone="danger">{alert}</Notice>)}
      <Usage guest={guest} />
      {machine && <MachineFigures machine={machine} />}
      <div className="grid gap-3 max-lg:shrink-0 lg:min-h-110 lg:flex-1 lg:grid-cols-10">
        <History />
        <Sites sites={sites} />
      </div>
    </>
  )
}

function PowerButtons({ vpsName }: { vpsName: string }) {
  const [confirmation, setConfirmation] = useState<Confirmation | null>(null)
  const power = (action: PowerAction, confirm?: string) => api('/vm/power', 'POST', { action, confirm })
  return (
    <div className="flex gap-2">
      <Button onClick={() => setConfirmation({
        title: 'Restart the VPS?', button: 'Restart', action: () => power('restart'),
        text: 'All apps on the VPS and this dashboard will be down until the VPS is running again.',
      })}>Restart</Button>
      <Button onClick={() => setConfirmation({
        title: 'Shut down the VPS?', button: 'Shut down', isDanger: true, typeName: vpsName, action: () => power('shutdown', vpsName),
        text: 'The dashboard runs inside the VPS, so it goes off too. You must start the VPS again on the Windows computer. You cannot start it from here.',
      })}>Shut down</Button>
      {confirmation && <ConfirmModal confirmation={confirmation} onClose={() => setConfirmation(null)} />}
    </div>
  )
}

function Usage({ guest: g }: { guest: GuestMetrics | null }) {
  return (
    <Figures label="Resources the VPS is using" figures={[
      usage('CPU', g?.cpu, g ? `Load ${g.load.map(l => num(l, 2)).join(' · ')}` : ' '),
      usage('RAM', g ? (g.memUsed / g.memTotal) * 100 : undefined, g ? `${bytes(g.memUsed)} / ${bytes(g.memTotal)}` : ' '),
      usage('Disk', g ? (g.diskUsed / g.diskTotal) * 100 : undefined, g ? `${bytes(g.diskUsed, 0)} / ${bytes(g.diskTotal, 0)}` : ' '),
      { name: 'Network receiving', value: g ? `${bytes(g.rx)}/s` : '–', detail: `Sending ${g ? `${bytes(g.tx)}/s` : '–'}` },
    ]} />
  )
}

const RANGES: { id: HistoryRange; name: string }[] = [{ id: '1h', name: '1 hour' }, { id: '24h', name: '24 hours' }, { id: '7d', name: '7 days' }]

function History() {
  const [range, setRange] = useState<HistoryRange>('1h')
  const { data, error } = usePoll<HistoryPoint[]>(`/history?range=${range}`, 30_000)
  const points = data ?? []
  const values = (key: Exclude<keyof HistoryPoint, 'ts'>) => points.map(point => point[key])
  const common = { times: points.map(({ ts }) => ts), showTime: range === '1h' ? time : dateTime }
  const percent = { ...common, max: 100, show: (value: number) => `${num(value)}%` }
  return (
    <Panel title="History" className="lg:col-span-7" actions={<Tabs label="Time range" tabs={RANGES} active={range} onSelect={setRange} />} bodyClass="flex flex-col">
      {error && <p role="alert" className="border-b border-line px-4 py-3 text-mini text-danger">{error}</p>}
      <div className="grid min-h-0 flex-1 max-md:divide-y max-md:divide-line md:grid-cols-2 md:grid-rows-2 md:*:odd:border-r md:*:odd:border-line md:*:nth-[n+3]:border-t md:*:nth-[n+3]:border-line">
        <LineChart name="CPU" {...percent} series={[{ label: 'CPU', values: values('cpu') }]} />
        <LineChart name="RAM" {...percent} series={[{ label: 'RAM', values: values('mem') }]} />
        <LineChart name="Network" {...common} show={value => `${bytes(value)}/s`} series={[{ label: 'Received', values: values('rx') }, { label: 'Sent', values: values('tx') }]} />
        <LineChart name="Disk" {...percent} series={[{ label: 'Disk', values: values('disk') }]} />
      </div>
    </Panel>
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
