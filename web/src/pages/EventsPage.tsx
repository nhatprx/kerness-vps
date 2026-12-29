import { useEffect, useState } from 'react'
import { dateTime, usePoll } from '../lib.ts'
import type { EventRow } from '../types.ts'
import { Button } from '../ui/Button.tsx'
import { Loading } from '../ui/Notice.tsx'
import { Select } from '../ui/Select.tsx'
import { Status, type Tone } from '../ui/Status.tsx'
import { Table } from '../ui/Table.tsx'

const KINDS: Record<EventRow['kind'], string> = { action: 'Action', alert: 'Alert', recovery: 'Resolved', auth: 'Access' }
const EVERYBODY = '', NOBODY = '-' // neither can be a name
/** As many as the server sends at once. */
const AT_ONCE = 200

function resultOf({ kind, ok }: EventRow): { tone: Tone; text: string } {
  if (kind === 'alert') return { tone: 'danger', text: 'Problem' }
  return ok ? { tone: 'success', text: 'Success' } : { tone: 'danger', text: 'Failed' }
}

export function EventsPage({ lastEventId }: { lastEventId: number | undefined }) {
  const [person, setPerson] = useState(EVERYBODY)
  const [kind, setKind] = useState('')
  /** The ID above each step back in time. Without any, the newest events are shown. */
  const [steps, setSteps] = useState<number[]>([])
  const query = new URLSearchParams({
    ...(person !== EVERYBODY && { person: person === NOBODY ? '' : person }), ...(kind && { kind }), ...(steps.length > 0 && { before: String(steps.at(-1)) }),
  }).toString()
  const { data, error, reload } = usePoll<EventRow[]>(`/events${query && `?${query}`}`, 60_000)
  const { data: people } = usePoll<string[]>('/events/people', 60_000)
  useEffect(() => { void reload() }, [lastEventId, reload])
  const older = data && data.length >= AT_ONCE ? data.at(-1)!.id : null
  return (
    <>
      <div className="flex shrink-0 flex-wrap items-center gap-2">
        <Select aria-label="Person" className="w-44" value={person} onChange={value => { setPerson(value); setSteps([]) }} options={[
          { value: EVERYBODY, name: 'Everybody' }, ...(people ?? []).map(name => ({ value: name, name })), { value: NOBODY, name: 'No person' },
        ]} />
        <Select aria-label="Type" className="w-36" value={kind} onChange={value => { setKind(value); setSteps([]) }}
          options={[{ value: '', name: 'All types' }, ...Object.entries(KINDS).map(([value, name]) => ({ value, name }))]} />
        {(older !== null || steps.length > 0) && <div className="ml-auto flex gap-2">
          <Button disabled={steps.length === 0} onClick={() => setSteps(steps.slice(0, -1))}>Newer events</Button>
          {/* A second click before the answer must not count as another step. */}
          <Button disabled={older === null || older === steps.at(-1)} onClick={() => setSteps([...steps, older!])}>Older events</Button>
        </div>}
      </div>
      {(!data || error) && <Loading error={error} />}
      {data && <Table key={query} label="Events" isPaged items={data} idOf={({ id }) => id} empty={query ? 'No matching events.' : 'No events yet.'} columns={[
        { name: 'Event', isWrapped: true, show: ({ message }) => message },
        { name: 'Person', width: 'w-32', show: ({ person }) => person || '–' },
        { name: 'Type', width: 'w-32', show: ({ kind }) => KINDS[kind] },
        { name: 'Result', width: 'w-32', show: event => { const { tone, text } = resultOf(event); return <Status tone={tone}>{text}</Status> } },
        { name: 'Time', width: 'w-40', isNumber: true, show: ({ ts }) => dateTime(ts) },
      ]} />}
    </>
  )
}
