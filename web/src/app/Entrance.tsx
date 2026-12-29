import { CircleAlert } from 'lucide-react'
import type { ReactNode } from 'react'
import { Button } from '../ui/Button.tsx'
import { ThemeSwitch } from '../ui/ThemeSwitch.tsx'
import { Mark } from './Mark.tsx'

interface Props { title: string; error: string; button: string; isDisabled: boolean; onSubmit: () => void; children: ReactNode }

/** As long as the server does not say what to show, or refuses this device. The page asks again by itself. */
export const NoAnswer = ({ error }: { error: string }) => (
  <Entrance title="Cannot open the dashboard" error={error} button="Trying again…" isDisabled onSubmit={() => {}}>{null}</Entrance>
)

/** The frame of the pages before the dashboard: one form in the middle. */
export function Entrance({ title, error, button, isDisabled, onSubmit, children }: Props) {
  return (
    <div className="flex min-h-dvh flex-col bg-panel dark:bg-page">
      <header className="flex h-16 shrink-0 items-center justify-between gap-6 px-6">
        <span className="flex items-center gap-3 text-regular"><Mark />VPS Control</span>
        <ThemeSwitch />
      </header>
      <main className="flex flex-1 items-center justify-center p-6 pb-22">
        <form onSubmit={e => { e.preventDefault(); onSubmit() }} className="flex w-100 max-w-full flex-col gap-4 rounded-modal border border-line bg-page p-8 dark:bg-panel">
          <h1 className="mb-2 text-display">{title}</h1>
          {children}
          {error && <p role="alert" className="flex gap-2 text-mini text-danger"><CircleAlert aria-hidden size={16} className="mt-0.5 shrink-0" />{error}</p>}
          <Button type="submit" look="primary" className="h-10 w-full" disabled={isDisabled}>{button}</Button>
        </form>
      </main>
    </div>
  )
}
