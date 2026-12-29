import { fireEvent, render, screen, within } from '@testing-library/react'
import type { ReactNode } from 'react'
import { ToastProvider } from '../src/ui/toast.tsx'
import { answers } from './samples.ts'
import { serve, type Answers } from './server.ts'

/** A page with the sample data, and what it asks the server to change. */
export function start(page: ReactNode, more: Answers = {}) {
  const requests = serve({ ...answers, ...more })
  render(<ToastProvider>{page}</ToastProvider>)
  return () => requests.filter(({ method }) => method !== 'GET')
}

/** An answer that waits until the test lets it go, to see what is offered meanwhile. */
export function held(result: unknown = { ok: true }) {
  const { promise, resolve } = Promise.withResolvers<void>()
  return { answer: () => promise.then(() => result), release: () => resolve() }
}

export const click = (name: string, inside = screen as Pick<typeof screen, 'getByRole'>) => fireEvent.click(inside.getByRole('button', { name }))
export const button = (name: string, inside = screen as Pick<typeof screen, 'getByRole'>) => inside.getByRole<HTMLButtonElement>('button', { name })
export const type = (label: string | RegExp, value: string) => fireEvent.change(screen.getByLabelText(label, { selector: 'input, select, textarea' }), { target: { value } })
export const dialog = (name?: string) => within(screen.getByRole('dialog', name ? { name } : {}))
/** The row of a table that starts with this text. */
export const row = (start: string) => within(screen.getAllByRole('row').find(one => one.textContent.startsWith(start))!)
export const alertText = async () => (await screen.findByRole('alert')).textContent
