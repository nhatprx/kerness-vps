import { useState } from 'react'
import { api, usePoll } from '../lib.ts'
import type { Container, Verb } from '../types.ts'
import { ConfirmModal, type Confirmation } from '../ui/ConfirmModal.tsx'
import { LogModal } from '../ui/LogModal.tsx'
import { Loading } from '../ui/Notice.tsx'
import { Status, type Tone } from '../ui/Status.tsx'
import { Table, TwoLines } from '../ui/Table.tsx'
import { useAction } from '../ui/useAction.ts'

/** One that crashes again and again, or that is paused, is not off: it has to be possible to stop it. */
const IS_ON = ['running', 'restarting', 'paused']

function toneOf({ state, status }: Container): Tone {
  if (state === 'restarting') return 'warning'
  return state !== 'running' ? 'neutral' : status.includes('unhealthy') ? 'danger' : 'success'
}

export function DockerPage() {
  const { data, error, reload } = usePoll<Container[]>('/containers', 10_000)
  const { isPending, run } = useAction()
  const [log, setLog] = useState<string | null>(null)
  const [confirmation, setConfirmation] = useState<Confirmation | null>(null)
  const act = async (name: string, verb: Verb) => { await api('/containers', 'POST', { name, verb }); await reload() }

  const actionsOf = ({ name, state }: Container) => [
    { name: 'View log', onSelect: () => setLog(name) },
    ...(isPending ? [] : IS_ON.includes(state) ? [
      { name: 'Restart', onSelect: () => setConfirmation({ title: `Restart ${name}?`, text: 'This app will be down for a moment.', button: 'Restart', action: () => act(name, 'restart') }) },
      { name: 'Stop', onSelect: () => setConfirmation({ title: `Stop ${name}?`, text: 'This app will not work until you start it again.', button: 'Stop', action: () => act(name, 'stop') }) },
    ] : [{ name: 'Start', onSelect: () => { void run(() => act(name, 'start')) } }]),
  ]
  return (
    <>
      {(!data || error) && <Loading error={error} />}
      {data && <Table label="Containers" items={data} idOf={({ id }) => id} nameOf={({ name }) => name} actionsOf={actionsOf} isPaged={data.length > 25}
        empty="The VPS has no containers yet."
        columns={[
          { name: 'Container', show: ({ name, image }) => <TwoLines main={name} sub={image} /> },
          { name: 'Status', width: 'w-52', show: container => <Status tone={toneOf(container)}>{container.status}</Status> },
          { name: 'CPU', width: 'w-20', isNumber: true, show: ({ cpu }) => cpu ?? '–' },
          { name: 'RAM', width: 'w-28', isNumber: true, show: ({ mem }) => mem?.split(' / ')[0] ?? '–' },
          { name: 'Ports', width: 'w-52', show: ({ ports }) => ports || '–' },
        ]} />}
      {log && <LogModal name={log} path={`/containers/logs?name=${encodeURIComponent(log)}`} onClose={() => setLog(null)} />}
      {confirmation && <ConfirmModal confirmation={confirmation} onClose={() => setConfirmation(null)} />}
    </>
  )
}
