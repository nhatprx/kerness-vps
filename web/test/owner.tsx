import { fireEvent, render, screen, within } from '@testing-library/react'
import type { ReactNode } from 'react'
import { vi } from 'vitest'
import { ToastProvider } from '../src/ui/toast.tsx'
import { answers } from './samples.ts'
import { serve, type Answers } from './server.ts'

// What the tests of the forms of the owner have in common.

/** Draws a page against the server, and returns the requests that change something. */
export function open(page: ReactNode, more: Answers = {}) {
  const requests = serve({ ...answers, ...more })
  render(<ToastProvider>{page}</ToastProvider>)
  return () => requests.filter(({ method }) => method !== 'GET')
}

/** An answer that comes only when the test says so, to see what happens in the meantime. */
export function held() {
  const { promise, resolve } = Promise.withResolvers<unknown>()
  return { answer: () => promise, resolve }
}

export const button = (name: string, place: HTMLElement = document.body) => within(place).getByRole<HTMLButtonElement>('button', { name })
export const click = (name: string, place?: HTMLElement) => fireEvent.click(button(name, place))
export const type = (label: string, value: string) => fireEvent.change(screen.getByLabelText(label, { selector: 'input, select, textarea' }), { target: { value } })
export const dialog = (title: string) => screen.findByRole<HTMLDialogElement>('dialog', { name: title })
export const noDialog = () => screen.queryByRole('dialog')
export const alerted = async () => (await screen.findByRole('alert')).textContent

export const row = async (name: string) => (await screen.findAllByRole('row')).find(one => one.textContent.startsWith(name))
  ?? Promise.reject(new Error(`No row ${name}`))

/** Keeps what is offered for download, to see what is in it and that it is thrown away. */
export function downloads() {
  const create = vi.spyOn(URL, 'createObjectURL')
  const revoke = vi.spyOn(URL, 'revokeObjectURL')
  return {
    text: () => (create.mock.lastCall![0] as Blob).text(),
    isThrownAway: (link: HTMLElement) => revoke.mock.calls.some(([url]) => url === link.getAttribute('href')),
  }
}
