import { X } from 'lucide-react'
import { useEffect, useId, useLayoutEffect, useRef, type ReactNode } from 'react'
import { Button } from './Button.tsx'
import { IconButton } from './IconButton.tsx'
import { useWhileShown } from './useAction.ts'

const sizes = { small: 'w-110', medium: 'w-140', large: 'w-220' }

interface Props {
  title: string
  size?: keyof typeof sizes
  /** Left out when it only shows something. */
  submitLabel?: string
  isDanger?: boolean
  isPending?: boolean
  /** While true, neither the X nor Esc closes it: the answer can be seen only here. */
  isKept?: boolean
  onSubmit?: () => void
  onClose: () => void
  /** Instead of the usual buttons. */
  footer?: ReactNode
  children: ReactNode
}

/** Open while it is rendered. The X or Esc closes it, a click outside does not, so nobody loses typed text by accident. */
export function Modal({ title, size = 'small', submitLabel, isDanger, isPending, isKept, onSubmit, onClose, footer, children }: Props) {
  const dialog = useRef<HTMLDialogElement>(null)
  const titleId = useId()
  useEffect(() => {
    dialog.current?.showModal()
    // The browser would choose the X, so Enter would close the modal.
    const start = dialog.current?.querySelector<HTMLElement>('input:enabled, textarea:enabled') ?? dialog.current
    start?.focus()
  }, [])
  const closed = useWhileShown(onClose)
  // After an action the parent just takes the modal away. The browser gives the focus back only when the dialog is closed before.
  useLayoutEffect(() => { const shown = dialog.current; return () => shown?.close() }, [])
  const close = () => dialog.current?.close()
  return (
    <dialog ref={dialog} tabIndex={-1} aria-labelledby={titleId} onCancel={e => { if (isKept) e.preventDefault() }} onClose={closed}
      className={`m-auto max-h-[calc(100dvh-2rem)] max-w-[calc(100vw-2rem)] rounded-modal border border-line bg-raised text-text shadow-raised outline-none
        backdrop:bg-scrim backdrop:backdrop-blur-md ${sizes[size]}`}>
      <form onSubmit={e => { e.preventDefault(); onSubmit?.() }}>
        <header className="flex h-12 items-center justify-between gap-4 border-b border-line pr-2.75 pl-5">
          <h2 id={titleId} title={title} className="min-w-0 truncate text-regular">{title}</h2>
          <IconButton label="Close" icon={X} disabled={isKept} onClick={close} />
        </header>
        <div className="flex flex-col gap-4 px-5 py-4 text-mini text-text-secondary">{children}</div>
        {(footer ?? submitLabel) && (
          <footer className="flex min-h-12 items-center justify-end gap-2 border-t border-line px-5 py-1.5">
            {footer ?? <>
              <Button disabled={isKept} onClick={close}>Cancel</Button>
              <Button type="submit" look={isDanger ? 'danger' : 'primary'} disabled={isPending} className="min-w-20">{submitLabel}</Button>
            </>}
          </footer>
        )}
      </form>
    </dialog>
  )
}
