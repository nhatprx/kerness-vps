import { CircleAlert, CircleCheck } from 'lucide-react'
import { createContext, useCallback, useContext, useEffect, useRef, useState, type ReactNode } from 'react'

type ShowToast = (text: string, isError?: boolean) => void
interface Toast { id: number; text: string; isError: boolean }

const ToastContext = createContext<ShowToast>(() => {})
/** Shows a short message at the top right. */
export const useToast = () => useContext(ToastContext)

export function ToastProvider({ children }: { children: ReactNode }) {
  const [toasts, setToasts] = useState<Toast[]>([])
  const region = useRef<HTMLDivElement>(null)
  useEffect(() => {
    // Shown again for each change, because what was shown last lies on top, also over an open modal.
    region.current?.hidePopover()
    if (toasts.length > 0) region.current?.showPopover()
  }, [toasts])
  const show = useCallback<ShowToast>((text, isError = false) => {
    const id = performance.now()
    setToasts(all => [...all.slice(-3), { id, text, isError }])
    setTimeout(() => setToasts(all => all.filter(one => one.id !== id)), isError ? 9000 : 5000)
  }, [])
  return (
    <ToastContext value={show}>
      {children}
      {/* It can lie over a button, and a click has to reach that. */}
      <div ref={region} popover="manual" aria-live="polite"
        className="pointer-events-none inset-auto top-17 right-5 w-90 max-w-[calc(100vw-2.5rem)] overflow-visible bg-transparent text-text">
        {toasts.map(({ id, text, isError }) => {
          const Icon = isError ? CircleAlert : CircleCheck
          return (
            <p key={id} role={isError ? 'alert' : 'status'} className="mb-2 flex gap-2 rounded-menu border border-line-strong bg-overlay p-3 text-mini shadow-overlay">
              <Icon aria-hidden size={16} className={`mt-0.5 shrink-0 ${isError ? 'text-danger-mark' : 'text-success-mark'}`} />
              <span className="min-w-0 wrap-anywhere">{text}</span>
            </p>
          )
        })}
      </div>
    </ToastContext>
  )
}
