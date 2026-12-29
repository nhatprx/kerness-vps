import { Ellipsis } from 'lucide-react'
import { useId, useRef } from 'react'
import { IconButton } from './IconButton.tsx'

export interface Action { name: string; onSelect: () => void }

/** The "..." button of a table row. Its menu stays inside the window. Without actions the button is there but does nothing. */
export function ActionMenu({ label, actions }: { label: string; actions: Action[] }) {
  const id = useId()
  const menu = useRef<HTMLDivElement>(null)
  return (
    <>
      <IconButton label={label} title="Thao tác" icon={Ellipsis} popoverTarget={id} disabled={actions.length === 0} className="ml-auto" />
      <div ref={menu} id={id} popover="auto"
        className="inset-auto m-0 mt-1 w-44 rounded-menu border border-line-strong bg-overlay p-1 text-mini text-text shadow-overlay
          [position-area:bottom_span-left] [position-try-fallbacks:flip-block]">
        {actions.map(({ name, onSelect }) => (
          <button key={name} type="button" className="flex h-8 w-full items-center rounded-control px-2 text-text-secondary hover:bg-hover hover:text-text"
            onClick={() => {
              // Closed first, so the focus is back on the "..." button when a modal opens and later closes.
              menu.current?.hidePopover()
              onSelect()
            }}>{name}</button>
        ))}
      </div>
    </>
  )
}
