import { ChevronLeft, ChevronRight } from 'lucide-react'
import { IconButton } from './IconButton.tsx'
import { Select } from './Select.tsx'

const SIZES = [25, 50, 100]
export interface Paging { page: number; size: number }

/** The first, the last, and the pages around this one. `null` stands for the pages left out. */
function pagesToShow(page: number, last: number): (number | null)[] {
  const near = [...new Set([1, page - 1, page, page + 1, last])].filter(one => one >= 1 && one <= last)
  return near.flatMap((one, i) => (i > 0 && one - near[i - 1]! > 1 ? [null, one] : [one]))
}

/** The same bar under every long table, always as high. */
export function Pagination({ label, total, paging: { page, size }, onChange }: { label: string; total: number; paging: Paging; onChange: (paging: Paging) => void }) {
  const last = Math.max(1, Math.ceil(total / size))
  const go = (next: number) => onChange({ page: next, size })
  return (
    <nav aria-label={`Trang của ${label}`} className="flex min-h-12 shrink-0 flex-wrap items-center gap-x-1 gap-y-2 border-t border-line bg-panel px-4 py-2 text-micro text-text-muted">
      <span className="mr-auto">{total === 0 ? 'Không có dòng nào' : `${(page - 1) * size + 1}-${Math.min(page * size, total)} trong ${total}`}</span>
      <Select aria-label="Số dòng mỗi trang" className="w-32" value={size} onChange={value => onChange({ page: 1, size: Number(value) })}
        options={SIZES.map(one => ({ value: String(one), name: `${one} mỗi trang` }))} />
      {last > 1 && <div className="ml-2 flex items-center gap-1">
        <IconButton label="Trang trước" icon={ChevronLeft} disabled={page === 1} onClick={() => go(page - 1)} />
        {pagesToShow(page, last).map((one, i) => one === null ? <span key={`gap-${i}`}>…</span> : (
          <button key={one} type="button" aria-label={`Trang ${one}`} aria-current={one === page ? 'page' : undefined} onClick={() => go(one)}
            className={`flex h-7 min-w-7 items-center justify-center rounded-control px-2 transition-colors ${one === page ? 'bg-selected text-text' : 'hover:bg-hover'}`}>{one}</button>
        ))}
        <IconButton label="Trang sau" icon={ChevronRight} disabled={page === last} onClick={() => go(page + 1)} />
      </div>}
    </nav>
  )
}
