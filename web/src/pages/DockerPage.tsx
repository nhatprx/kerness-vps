import { useState } from 'react'
import { api, usePoll } from '../lib.ts'
import type { Container, Verb } from '../types.ts'
import { ConfirmModal, type Confirmation } from '../ui/ConfirmModal.tsx'
import { LogModal } from '../ui/LogModal.tsx'
import { Loading } from '../ui/Notice.tsx'
import { Status } from '../ui/Status.tsx'
import { Table, TwoLines } from '../ui/Table.tsx'
import { useAction } from '../ui/useAction.ts'

export function DockerPage() {
  const { data, error, reload } = usePoll<Container[]>('/containers', 10_000)
  const { isPending, run } = useAction()
  const [log, setLog] = useState<string | null>(null)
  const [confirmation, setConfirmation] = useState<Confirmation | null>(null)
  const act = async (name: string, verb: Verb) => { await api('/containers', 'POST', { name, verb }); await reload() }

  const actionsOf = ({ name, state }: Container) => [
    { name: 'Xem log', onSelect: () => setLog(name) },
    ...(isPending ? [] : state === 'running' ? [
      { name: 'Khởi động lại', onSelect: () => setConfirmation({ title: `Khởi động lại ${name}?`, text: 'App này sẽ gián đoạn trong giây lát.', button: 'Khởi động lại', action: () => act(name, 'restart') }) },
      { name: 'Dừng', onSelect: () => setConfirmation({ title: `Dừng ${name}?`, text: 'App này sẽ ngừng phục vụ cho tới khi bạn chạy lại.', button: 'Dừng', action: () => act(name, 'stop') }) },
    ] : [{ name: 'Chạy', onSelect: () => { void run(() => act(name, 'start')) } }]),
  ]
  return (
    <>
      {(!data || error) && <Loading error={error} />}
      {data && <Table label="Container" items={data} idOf={({ id }) => id} nameOf={({ name }) => name} actionsOf={actionsOf} isPaged={data.length > 25}
        empty="VPS chưa có container nào."
        columns={[
          { name: 'Container', show: ({ name, image }) => <TwoLines main={name} sub={image} /> },
          { name: 'Trạng thái', width: 'w-52', show: ({ state, status }) => <Status tone={state !== 'running' ? 'neutral' : status.includes('unhealthy') ? 'danger' : 'success'}>{status}</Status> },
          { name: 'CPU', width: 'w-20', isNumber: true, show: ({ cpu }) => cpu ?? '–' },
          { name: 'RAM', width: 'w-28', isNumber: true, show: ({ mem }) => mem?.split(' / ')[0] ?? '–' },
          { name: 'Cổng', width: 'w-52', show: ({ ports }) => ports || '–' },
        ]} />}
      {log && <LogModal name={log} path={`/containers/logs?name=${encodeURIComponent(log)}`} onClose={() => setLog(null)} />}
      {confirmation && <ConfirmModal confirmation={confirmation} onClose={() => setConfirmation(null)} />}
    </>
  )
}
