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

export function OverviewPage({ snap: { vmName, guest, guestError, machine, activeAlerts, sites } }: { snap: Snapshot }) {
  return (
    <>
      <div className="flex shrink-0 flex-wrap items-center justify-between gap-2">
        <p className="text-mini text-text-secondary">
          {guest ? [guest.os, `${guest.cores} CPU`, `${bytes(guest.memTotal)} RAM`, `đã chạy ${duration(guest.uptimeSec)}`].join(' · ') : guestError ? 'Chưa có số liệu của VPS' : 'Đang lấy số liệu của VPS…'}
        </p>
        <PowerButtons vpsName={vmName} />
      </div>
      {guestError && <Notice tone="warning">Không lấy được số liệu bên trong VPS. {guestError}</Notice>}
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
        title: 'Khởi động lại VPS?', button: 'Khởi động lại', action: () => power('restart'),
        text: 'Mọi app trên VPS và cả dashboard này sẽ gián đoạn cho tới khi VPS chạy lại.',
      })}>Khởi động lại</Button>
      <Button onClick={() => setConfirmation({
        title: 'Tắt VPS?', button: 'Tắt VPS', isDanger: true, typeName: vpsName, action: () => power('shutdown', vpsName),
        text: 'Dashboard nằm trong VPS nên sẽ tắt theo. Bạn phải bật lại VPS trên máy Windows, không bật lại được từ đây.',
      })}>Tắt</Button>
      {confirmation && <ConfirmModal confirmation={confirmation} onClose={() => setConfirmation(null)} />}
    </div>
  )
}

function Usage({ guest: g }: { guest: GuestMetrics | null }) {
  return (
    <Figures label="Tài nguyên VPS đang dùng" figures={[
      usage('CPU', g?.cpu, g ? `Tải ${g.load.map(l => num(l, 2)).join(' · ')}` : ' '),
      usage('RAM', g ? (g.memUsed / g.memTotal) * 100 : undefined, g ? `${bytes(g.memUsed)} / ${bytes(g.memTotal)}` : ' '),
      usage('Ổ đĩa', g ? (g.diskUsed / g.diskTotal) * 100 : undefined, g ? `${bytes(g.diskUsed, 0)} / ${bytes(g.diskTotal, 0)}` : ' '),
      { name: 'Mạng đang nhận', value: g ? `${bytes(g.rx)}/s` : '–', detail: `Đang gửi ${g ? `${bytes(g.tx)}/s` : '–'}` },
    ]} />
  )
}

const RANGES: { id: HistoryRange; name: string }[] = [{ id: '1h', name: '1 giờ' }, { id: '24h', name: '24 giờ' }, { id: '7d', name: '7 ngày' }]

function History() {
  const [range, setRange] = useState<HistoryRange>('1h')
  const { data, error } = usePoll<HistoryPoint[]>(`/history?range=${range}`, 30_000)
  const points = data ?? []
  const values = (key: Exclude<keyof HistoryPoint, 'ts'>) => points.map(point => point[key])
  const common = { times: points.map(({ ts }) => ts), showTime: range === '1h' ? time : dateTime }
  const percent = { ...common, max: 100, show: (value: number) => `${num(value)}%` }
  return (
    <Panel title="Lịch sử" className="lg:col-span-7" actions={<Tabs label="Khoảng thời gian" tabs={RANGES} active={range} onSelect={setRange} />} bodyClass="flex flex-col">
      {error && <p role="alert" className="border-b border-line px-4 py-3 text-mini text-danger">{error}</p>}
      <div className="grid min-h-0 flex-1 max-md:divide-y max-md:divide-line md:grid-cols-2 md:grid-rows-2 md:*:odd:border-r md:*:odd:border-line md:*:nth-[n+3]:border-t md:*:nth-[n+3]:border-line">
        <LineChart name="CPU" {...percent} series={[{ label: 'CPU', values: values('cpu') }]} />
        <LineChart name="RAM" {...percent} series={[{ label: 'RAM', values: values('mem') }]} />
        <LineChart name="Mạng" {...common} show={value => `${bytes(value)}/s`} series={[{ label: 'Nhận', values: values('rx') }, { label: 'Gửi', values: values('tx') }]} />
        <LineChart name="Ổ đĩa" {...percent} series={[{ label: 'Ổ đĩa', values: values('disk') }]} />
      </div>
    </Panel>
  )
}

function Sites({ sites }: { sites: SiteStatus[] }) {
  return (
    <Panel title="Web đang theo dõi" className="lg:col-span-3" bodyClass="overflow-y-auto">
      {sites.length === 0
        ? <p className="p-4 text-mini text-text-muted">Thêm địa chỉ web trong phần <a href="#settings" className="text-text underline underline-offset-4">Cài đặt</a> để được báo khi web không truy cập được.</p>
        : <ul className="divide-y divide-line text-mini">{sites.map(({ url, ok, latencyMs, status, error }) => (
          <li key={url} className="flex flex-col gap-1 px-4 py-3">
            <span title={url} className="truncate">{url.replace(/^https?:\/\//, '')}</span>
            <span className="flex flex-wrap items-center gap-2 text-micro text-text-muted">
              <Status tone={ok === null ? 'neutral' : ok ? 'success' : 'danger'}>{ok === null ? 'Đang kiểm tra' : ok ? 'Truy cập được' : 'Không truy cập được'}</Status>
              <span className="min-w-0 wrap-anywhere">{ok ? `${latencyMs} ms` : error ?? (status && `Mã lỗi ${status}`)}</span>
            </span>
          </li>
        ))}</ul>}
    </Panel>
  )
}
