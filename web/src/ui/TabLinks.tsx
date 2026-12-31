import { useEffect, useRef } from 'react'

interface Props<Id extends string> { label: string; tabs: { id: Id; name: string }[]; active: Id; hrefOf: (id: Id) => string }

/** The parts of one thing, each with an address of its own. On a phone the row scrolls sideways. */
export function TabLinks<Id extends string>({ label, tabs, active, hrefOf }: Props<Id>) {
  const row = useRef<HTMLElement>(null)
  // Without moving the page: only the row itself scrolls.
  useEffect(() => {
    const shown = row.current?.querySelector<HTMLElement>('[aria-current]')
    if (row.current && shown) row.current.scrollLeft = shown.offsetLeft - (row.current.clientWidth - shown.offsetWidth) / 2
  }, [active])
  return (
    <nav ref={row} aria-label={label} className="relative flex shrink-0 gap-1 overflow-x-auto border-b border-line [scrollbar-width:none]">
      {tabs.map(({ id, name }) => (
        <a key={id} href={hrefOf(id)} aria-current={id === active ? 'page' : undefined}
          className={`flex h-9 shrink-0 items-center border-b-2 px-3 text-mini whitespace-nowrap -outline-offset-2 transition-colors ${
            id === active ? 'border-brand text-text' : 'border-transparent text-text-secondary hover:text-text'}`}>{name}</a>
      ))}
    </nav>
  )
}
