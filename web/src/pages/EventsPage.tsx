import { useEffect } from 'react'
import { dateTime, usePoll } from '../lib.ts'
import type { EventRow } from '../types.ts'
import { Loading } from '../ui/Notice.tsx'
import { Status, type Tone } from '../ui/Status.tsx'
import { Table } from '../ui/Table.tsx'

const KINDS: Record<EventRow['kind'], string> = { action: 'Thao tác', alert: 'Cảnh báo', recovery: 'Đã ổn lại', auth: 'Truy cập' }

function resultOf({ kind, ok }: EventRow): { tone: Tone; text: string } {
  if (kind === 'alert') return { tone: 'danger', text: 'Có sự cố' }
  return ok ? { tone: 'success', text: 'Thành công' } : { tone: 'danger', text: 'Thất bại' }
}

export function EventsPage({ lastEventId }: { lastEventId: number | undefined }) {
  const { data, error, reload } = usePoll<EventRow[]>('/events', 60_000)
  useEffect(() => { void reload() }, [lastEventId, reload])
  return (
    <>
      {(!data || error) && <Loading error={error} />}
      {data && <Table label="Nhật ký" isPaged items={data} idOf={({ id }) => id} empty="Chưa có sự kiện nào." columns={[
        { name: 'Nội dung', isWrapped: true, show: ({ message }) => message },
        { name: 'Loại', width: 'w-32', show: ({ kind }) => KINDS[kind] },
        { name: 'Kết quả', width: 'w-32', show: event => { const { tone, text } = resultOf(event); return <Status tone={tone}>{text}</Status> } },
        { name: 'Lúc', width: 'w-40', isNumber: true, show: ({ ts }) => dateTime(ts) },
      ]} />}
    </>
  )
}
