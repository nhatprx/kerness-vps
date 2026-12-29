import { useState } from 'react'
import { api, bytes, num, usePoll } from '../lib.ts'
import type { Process, Service, Verb } from '../types.ts'
import { ConfirmModal, type Confirmation } from '../ui/ConfirmModal.tsx'
import { LogModal } from '../ui/LogModal.tsx'
import { Loading } from '../ui/Notice.tsx'
import { Status, type Tone } from '../ui/Status.tsx'
import { Table, TwoLines } from '../ui/Table.tsx'
import { Tabs } from '../ui/Tabs.tsx'
import { useAction } from '../ui/useAction.ts'

type View = 'services' | 'processes'

export function ServicesPage() {
  const [view, setView] = useState<View>('services')
  const [search, setSearch] = useState('')
  return (
    <>
      <div className="flex shrink-0 flex-wrap items-center justify-between gap-2">
        <Tabs<View> label="Bảng đang xem" tabs={[{ id: 'services', name: 'Dịch vụ' }, { id: 'processes', name: 'Tiến trình' }]} active={view} onSelect={setView} />
        {view === 'services'
          ? <input type="search" aria-label="Tìm dịch vụ" placeholder="Tìm dịch vụ" value={search} onChange={e => setSearch(e.target.value)} className="field h-8 w-56 px-3 text-mini" />
          : <p className="text-mini text-text-muted">Những chương trình đang dùng nhiều CPU nhất</p>}
      </div>
      {view === 'services' ? <Services search={search.trim().toLowerCase()} /> : <Processes />}
    </>
  )
}

const BACKGROUND = /^(ssh|sshd|docker|incus|cloudflared|tailscaled|systemd-networkd|NetworkManager|vps-control)\.service$/
const warningFor = (name: string) => (BACKGROUND.test(name) ? ' Đây là dịch vụ nền: dừng nó có thể làm mất kết nối hoặc làm app ngừng chạy.' : '')

function stateOf({ active, sub }: Service): { rank: number; tone: Tone; text: string } {
  if (active === 'failed') return { rank: 0, tone: 'danger', text: 'Lỗi' }
  if (sub === 'running') return { rank: 1, tone: 'success', text: 'Đang chạy' }
  return { rank: 2, tone: 'neutral', text: active === 'active' ? 'Đã chạy xong' : 'Không chạy' }
}

function Services({ search }: { search: string }) {
  const { data, error, reload } = usePoll<Service[]>('/services', 15_000)
  const { isPending, run } = useAction()
  const [log, setLog] = useState<string | null>(null)
  const [confirmation, setConfirmation] = useState<Confirmation | null>(null)
  const act = async (name: string, verb: Verb) => { await api('/services', 'POST', { name, verb }); await reload() }
  const found = data?.filter(({ name, description }) => `${name} ${description}`.toLowerCase().includes(search))
    .sort((a, b) => stateOf(a).rank - stateOf(b).rank || a.name.localeCompare(b.name))

  const actionsOf = ({ name, active }: Service) => [
    { name: 'Xem log', onSelect: () => setLog(name) },
    ...(isPending ? [] : active === 'active' ? [
      { name: 'Khởi động lại', onSelect: () => setConfirmation({ title: `Khởi động lại ${name}?`, text: `Dịch vụ sẽ gián đoạn trong giây lát.${warningFor(name)}`, button: 'Khởi động lại', action: () => act(name, 'restart') }) },
      { name: 'Dừng', onSelect: () => setConfirmation({ title: `Dừng ${name}?`, text: `Dịch vụ sẽ ngừng cho tới khi bạn chạy lại.${warningFor(name)}`, button: 'Dừng', action: () => act(name, 'stop') }) },
    ] : [{ name: 'Chạy', onSelect: () => { void run(() => act(name, 'start')) } }]),
  ]
  return (
    <>
      {(!data || error) && <Loading error={error} />}
      {found && <Table key={search} label="Dịch vụ" isPaged items={found} idOf={({ name }) => name} nameOf={({ name }) => name} actionsOf={actionsOf}
        empty={search ? 'Không có dịch vụ nào khớp.' : 'Không có dịch vụ nào.'}
        columns={[
          { name: 'Dịch vụ', show: ({ name, description }) => <TwoLines main={name.replace(/\.service$/, '')} sub={description} /> },
          { name: 'Trạng thái', width: 'w-40', show: service => { const { tone, text } = stateOf(service); return <Status tone={tone}>{text}</Status> } },
        ]} />}
      {log && <LogModal name={log} path={`/services/logs?name=${encodeURIComponent(log)}`} onClose={() => setLog(null)} />}
      {confirmation && <ConfirmModal confirmation={confirmation} onClose={() => setConfirmation(null)} />}
    </>
  )
}

function Processes() {
  const { data, error } = usePoll<Process[]>('/processes', 10_000)
  if (!data) return <Loading error={error} />
  return (
    <Table label="Tiến trình" items={data} idOf={({ pid }) => pid} empty="Không có tiến trình nào." columns={[
      { name: 'Lệnh', show: ({ command }) => command },
      { name: 'Số tiến trình', width: 'w-32', isNumber: true, show: ({ pid }) => String(pid) },
      { name: 'Người chạy', width: 'w-40', show: ({ user }) => user },
      { name: 'CPU', width: 'w-24', isNumber: true, show: ({ cpu }) => `${num(cpu, 1)}%` },
      { name: 'RAM', width: 'w-28', isNumber: true, show: ({ rss }) => bytes(rss) },
    ]} />
  )
}
