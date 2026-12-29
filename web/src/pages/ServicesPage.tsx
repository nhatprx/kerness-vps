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
        <Tabs<View> label="Table to show" tabs={[{ id: 'services', name: 'Services' }, { id: 'processes', name: 'Processes' }]} active={view} onSelect={setView} />
        {view === 'services'
          ? <input type="search" aria-label="Find a service" placeholder="Find a service" value={search} onChange={e => setSearch(e.target.value)} className="field h-8 w-56 px-3 text-mini" />
          : <p className="text-mini text-text-muted">The programs that use the most CPU now</p>}
      </div>
      {view === 'services' ? <Services search={search.trim().toLowerCase()} /> : <Processes />}
    </>
  )
}

const BACKGROUND = /^(ssh|sshd|docker|incus|cloudflared|tailscaled|systemd-networkd|NetworkManager|vps-control)\.service$/
const warningFor = (name: string) => (BACKGROUND.test(name) ? ' This is a system service: stopping it can cut your connection or stop your apps.' : '')

function stateOf({ active, sub }: Service): { rank: number; tone: Tone; text: string } {
  if (active === 'failed') return { rank: 0, tone: 'danger', text: 'Failed' }
  // Also a service that crashes right after each start.
  if (active === 'activating') return { rank: 1, tone: 'warning', text: sub.startsWith('auto-restart') ? 'Restarting' : 'Starting' }
  if (sub === 'running') return { rank: 2, tone: 'success', text: 'Running' }
  return { rank: 3, tone: 'neutral', text: active === 'active' ? 'Finished' : 'Not running' }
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
    { name: 'View log', onSelect: () => setLog(name) },
    ...(isPending ? [] : active === 'active' || active === 'activating' ? [
      { name: 'Restart', onSelect: () => setConfirmation({ title: `Restart ${name}?`, text: `The service will be down for a moment.${warningFor(name)}`, button: 'Restart', action: () => act(name, 'restart') }) },
      // Without the dashboard nobody could start it again.
      ...(name === 'vps-control.service' ? [] : [{ name: 'Stop', onSelect: () => setConfirmation({ title: `Stop ${name}?`, text: `The service will not work until you start it again.${warningFor(name)}`, button: 'Stop', action: () => act(name, 'stop') }) }]),
    ] : [{ name: 'Start', onSelect: () => { void run(() => act(name, 'start')) } }]),
  ]
  return (
    <>
      {(!data || error) && <Loading error={error} />}
      {found && <Table key={search} label="Services" isPaged items={found} idOf={({ name }) => name} nameOf={({ name }) => name} actionsOf={actionsOf}
        empty={search ? 'No matching services.' : 'No services.'}
        columns={[
          { name: 'Service', show: ({ name, description }) => <TwoLines main={name.replace(/\.service$/, '')} sub={description} /> },
          { name: 'Status', width: 'w-40', show: service => { const { tone, text } = stateOf(service); return <Status tone={tone}>{text}</Status> } },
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
    <Table label="Processes" items={data} idOf={({ pid }) => pid} empty="No processes." columns={[
      { name: 'Command', show: ({ command }) => command },
      { name: 'Process ID', width: 'w-32', isNumber: true, show: ({ pid }) => String(pid) },
      { name: 'User', width: 'w-40', show: ({ user }) => user },
      { name: 'CPU', width: 'w-24', isNumber: true, show: ({ cpu }) => `${num(cpu, 1)}%` },
      { name: 'RAM', width: 'w-28', isNumber: true, show: ({ rss }) => bytes(rss) },
    ]} />
  )
}
