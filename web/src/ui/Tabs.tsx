interface Props<Id extends string> { label: string; tabs: { id: Id; name: string }[]; active: Id; onSelect: (id: Id) => void }

/** Chooses one of a few views of the same frame. */
export function Tabs<Id extends string>({ label, tabs, active, onSelect }: Props<Id>) {
  return (
    <div role="group" aria-label={label} className="grid h-8 w-fit max-w-full shrink-0 auto-cols-[minmax(4rem,1fr)] grid-flow-col gap-0.5 rounded-menu bg-track p-1 text-mini">
      {tabs.map(({ id, name }) => (
        <button key={id} type="button" aria-pressed={id === active} onClick={() => onSelect(id)}
          className={`flex h-6 items-center justify-center rounded-mark px-3 whitespace-nowrap -outline-offset-2 transition-colors ${
            id === active ? 'bg-page text-text' : 'text-text-secondary hover:text-text'}`}>{name}</button>
      ))}
    </div>
  )
}
