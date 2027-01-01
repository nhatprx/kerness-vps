import { ArrowDown, ArrowUp } from 'lucide-react'
import { useState, type ReactNode } from 'react'
import { ActionMenu, type Action } from './ActionMenu.tsx'
import { Pagination } from './Pagination.tsx'
import { Select } from './Select.tsx'

const WIDTHS = { '4xl': '@min-3xl:@max-4xl:hidden', '5xl': '@min-3xl:@max-5xl:hidden', '6xl': '@min-3xl:@max-6xl:hidden' }

interface Column<Item> {
  name: string
  width?: string
  /** Aligned to the right, so that amounts can be compared. */
  isNumber?: boolean
  /** Left out where the frame has room for columns, but for fewer than all. The row still says it as a card. */
  from?: keyof typeof WIDTHS
  /** Left out where the row is a card, so that the card stays short. */
  isOnlyColumn?: boolean
  /** Shown in full on several lines, for text that somebody must read. */
  isWrapped?: boolean
  /** Makes the column one to sort by. What is null comes last. */
  sortBy?: (item: Item) => string | number | null
  show: (item: Item) => ReactNode
}
interface Props<Item> {
  label: string
  /** The first column names the row. */
  columns: Column<Item>[]
  items: Item[]
  idOf: (item: Item) => string | number
  nameOf?: (item: Item) => string
  actionsOf?: (item: Item) => Action[]
  /** In place of the rows when there are none. */
  empty: ReactNode
  /** Only a list that is always short goes without pages. */
  isPaged?: boolean
}

/** Every list. It scrolls inside its frame, and where the frame is narrow each row becomes a card. */
export function Table<Item>({ label, columns, items: given, idOf, nameOf, actionsOf, empty, isPaged }: Props<Item>) {
  const [paging, setPaging] = useState({ page: 1, size: 25 })
  const [sorting, setSorting] = useState<{ name: string; isDown: boolean } | null>(null)
  const sortable = columns.filter(({ sortBy }) => sortBy)
  /** Amounts start with the largest one, and all else with the first. The same column again turns the order around. */
  const sort = (name: string) => setSorting(old => ({ name, isDown: old?.name === name ? !old.isDown : !!columns.find(column => column.name === name)?.isNumber }))
  const items = sorting ? sorted(given, columns.find(({ name }) => name === sorting.name)?.sortBy, sorting.isDown) : given
  const page = Math.min(paging.page, Math.max(1, Math.ceil(items.length / paging.size)))
  const rows = isPaged ? items.slice((page - 1) * paging.size, page * paging.size) : items
  const padding = 'px-2 first:pl-4 last:pr-4 @max-3xl:px-0 @max-3xl:first:pl-0 @max-3xl:last:pr-0'
  return (
    <div className="@container flex shrink-0 flex-col overflow-hidden rounded-frame border border-line lg:min-h-60 lg:flex-1 lg:shrink">
      {/* As cards, the rows have no header to press. */}
      {sortable.length > 0 && given.length > 1 && <Select aria-label="Sort by" value={sorting?.name ?? ''} onChange={sort} className="m-3 mb-0 @min-3xl:hidden"
        options={[...(sorting ? [] : [{ value: '', name: 'Sort by…' }]), ...sortable.map(({ name }) => ({ value: name, name: `Sort by ${name}` }))]} />}
      <div className="min-h-0 flex-1 overflow-y-auto">
        <table aria-label={label} className="w-full table-fixed text-left text-mini text-text-secondary @max-3xl:block">
          <thead className="sticky top-0 z-10 bg-panel text-micro text-text-muted shadow-[inset_0_-1px_var(--color-line)] @max-3xl:hidden">
            <tr className="h-10.5">
              {columns.map(({ name, width = '', isNumber, sortBy, from }) => {
                const isChosen = sorting?.name === name
                const Arrow = sorting?.isDown ? ArrowDown : ArrowUp
                return (
                  <th key={name} scope="col" aria-sort={isChosen ? (sorting.isDown ? 'descending' : 'ascending') : undefined} className={`font-normal ${padding} ${width} ${from ? WIDTHS[from] : ''} ${isNumber ? 'text-right' : ''}`}>
                    {sortBy ? <button type="button" title={`Sort by ${name}`} onClick={() => sort(name)} className={`inline-flex max-w-full items-center gap-1 hover:text-text ${isChosen ? 'text-text' : ''}`}>
                      <span className="truncate">{name}</span>{isChosen && <Arrow aria-hidden size={12} className="shrink-0" />}
                    </button> : name}
                  </th>
                )
              })}
              {actionsOf && <th scope="col" className={`w-20 text-right font-normal ${padding}`}>Actions</th>}
            </tr>
          </thead>
          <tbody className="@max-3xl:block">
            {items.length === 0 && <tr className="@max-3xl:block"><td colSpan={columns.length + (actionsOf ? 1 : 0)} className="h-40 px-4 py-6 text-center text-text-muted @max-3xl:block">{empty}</td></tr>}
            {rows.map(item => (
              <tr key={idOf(item)} className="h-10.5 border-t border-line first:border-t-0 hover:bg-hover @max-3xl:grid @max-3xl:h-auto @max-3xl:grid-cols-[minmax(0,1fr)_auto] @max-3xl:items-center @max-3xl:gap-x-3 @max-3xl:gap-y-1.5 @max-3xl:px-4 @max-3xl:py-3">
                {columns.map(({ name, isNumber, isWrapped, from, isOnlyColumn, show }, i) => {
                  const shown = show(item)
                  const card = i === 0 ? 'order-1' : isOnlyColumn ? '@max-3xl:hidden' : 'order-3 col-span-full @max-3xl:flex items-center justify-between gap-4 text-right'
                  return (
                    <td key={name} title={typeof shown === 'string' && !isWrapped ? shown : undefined}
                      className={`${padding} ${card} ${from ? WIDTHS[from] : ''} ${isWrapped ? 'py-2 wrap-anywhere @max-3xl:py-0' : 'truncate'} ${i === 0 ? 'text-text' : '@min-3xl:text-left'} ${isNumber ? 'tabular-nums @min-3xl:text-right' : ''}`}>
                      {i > 0 && <span aria-hidden className="shrink-0 text-text-muted @min-3xl:hidden">{name}</span>}
                      {i > 0 ? <div className={`min-w-0 ${isWrapped ? '' : 'truncate'}`}>{shown}</div> : shown}
                    </td>
                  )
                })}
                {actionsOf && <td className={`order-2 ${padding}`}><ActionMenu label={`Actions for ${nameOf?.(item) ?? idOf(item)}`} actions={actionsOf(item)} /></td>}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      {isPaged && <Pagination label={label} total={items.length} paging={{ ...paging, page }} onChange={setPaging} />}
    </div>
  )
}

function sorted<Item>(items: Item[], sortBy: Column<Item>['sortBy'], isDown: boolean) {
  if (!sortBy) return items
  return items.toSorted((one, other) => {
    const [a, b] = [sortBy(one), sortBy(other)]
    if (a === null || b === null) return Number(a === null) - Number(b === null)
    const order = typeof a === 'string' || typeof b === 'string' ? String(a).localeCompare(String(b)) : a - b
    return isDown ? -order : order
  })
}

/** A name with a quieter line under it. */
export const TwoLines = ({ main, sub }: { main: ReactNode; sub: string }) => (
  <div className="min-w-0 py-1.5 @max-3xl:py-0">
    <p className="truncate text-text">{main}</p>
    <p title={sub} className="truncate text-micro text-text-muted">{sub}</p>
  </div>
)
