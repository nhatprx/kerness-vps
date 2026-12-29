import { useEffect } from 'react'
import { dateTime, usePoll } from '../lib.ts'
import type { EventRow } from '../types.ts'
import { Loading } from '../ui/Notice.tsx'
import { Status, type Tone } from '../ui/Status.tsx'
import { Table } from '../ui/Table.tsx'

const KINDS: Record<EventRow['kind'], string> = { action: 'Action', alert: 'Alert', recovery: 'Resolved', auth: 'Access' }

function resultOf({ kind, ok }: EventRow): { tone: Tone; text: string } {
  if (kind === 'alert') return { tone: 'danger', text: 'Problem' }
  return ok ? { tone: 'success', text: 'Success' } : { tone: 'danger', text: 'Failed' }
}

export function EventsPage({ lastEventId }: { lastEventId: number | undefined }) {
  const { data, error, reload } = usePoll<EventRow[]>('/events', 60_000)
  useEffect(() => { void reload() }, [lastEventId, reload])
  return (
    <>
      {(!data || error) && <Loading error={error} />}
      {data && <Table label="Events" isPaged items={data} idOf={({ id }) => id} empty="No events yet." columns={[
        { name: 'Event', isWrapped: true, show: ({ message }) => message },
        { name: 'Person', width: 'w-32', show: ({ person }) => person || '–' },
        { name: 'Type', width: 'w-32', show: ({ kind }) => KINDS[kind] },
        { name: 'Result', width: 'w-32', show: event => { const { tone, text } = resultOf(event); return <Status tone={tone}>{text}</Status> } },
        { name: 'Time', width: 'w-40', isNumber: true, show: ({ ts }) => dateTime(ts) },
      ]} />}
    </>
  )
}
