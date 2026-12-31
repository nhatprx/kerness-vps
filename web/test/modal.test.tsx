import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { useState } from 'react'
import { expect, test, vi } from 'vitest'
import { Shell } from '../src/app/Shell.tsx'
import { DockerPage } from '../src/pages/DockerPage.tsx'
import { Modal } from '../src/ui/Modal.tsx'
import { ToastProvider } from '../src/ui/toast.tsx'
import { useCopy } from '../src/ui/useAction.ts'
import { answers, member } from './samples.ts'
import { serve } from './server.ts'

const click = (name: string, place: HTMLElement = document.body) => fireEvent.click(within(place).getByRole('button', { name }))

test('an action that ends late does not close the next modal', async () => {
  const { promise, resolve } = Promise.withResolvers<unknown>()
  serve({ ...answers, 'POST /containers': () => promise })
  render(<ToastProvider><DockerPage /></ToastProvider>)
  await screen.findByRole('table', { name: 'Containers' })
  click('Stop')
  const first = screen.getByRole('dialog', { name: 'Stop cache?' })
  click('Stop', first)
  click('Cancel', first)
  click('Restart')
  await act(async () => { resolve({ ok: true }); await promise })
  await act(() => new Promise(done => setTimeout(done, 20)))
  screen.getByRole('dialog', { name: 'Restart cache?' })
})

// The browser gives the focus back to the button when a dialog closes, but not when it is only removed.
test('a modal that is taken away is closed first, and says nothing about it', () => {
  const onClose = vi.fn()
  const places: boolean[] = []
  const close = HTMLDialogElement.prototype.close
  vi.spyOn(HTMLDialogElement.prototype, 'close').mockImplementation(function (this: HTMLDialogElement) { places.push(this.isConnected); close.call(this) })
  function Page() {
    const [isOpen, setIsOpen] = useState(true)
    return isOpen ? <Modal title="Done" onClose={onClose}><button type="button" onClick={() => setIsOpen(false)}>Go</button></Modal> : null
  }
  render(<Page />)
  click('Go')
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(places).toEqual([true])
  expect(onClose).not.toHaveBeenCalled()
})

test('the menu of a narrow window closes when the window gets wide', async () => {
  const wide = Object.assign(new EventTarget(), { matches: false })
  const ask = vi.fn((_: string) => wide)
  vi.stubGlobal('matchMedia', ask)
  serve({ ...answers, 'GET /me': member })
  const { unmount } = render(<ToastProvider><Shell me={member} onSignOut={() => {}} /></ToastProvider>)
  await screen.findByRole('table', { name: 'Instances' })
  expect(ask).toHaveBeenCalledWith('(min-width: 64rem)')
  click('Open menu')
  screen.getByRole('dialog', { name: 'Menu' })
  act(() => { wide.dispatchEvent(new Event('change')) })
  expect(screen.queryByRole('dialog', { name: 'Menu' })).toBeNull()
  unmount()
})

// happy-dom has no layout, so this checks that no part of the page that a width hides is around the form.
test.each(['the menu of a narrow window', 'the sidebar of a wide one'])('changing the password from %s stays in sight when the width changes', async from => {
  const wide = Object.assign(new EventTarget(), { matches: false })
  vi.stubGlobal('matchMedia', () => wide)
  serve({ ...answers, 'GET /me': member })
  render(<ToastProvider><Shell me={member} onSignOut={() => {}} /></ToastProvider>)
  await screen.findByRole('table', { name: 'Instances' })
  const isMenu = from.startsWith('the menu')
  if (isMenu) click('Open menu')
  click('Change password', isMenu ? screen.getByRole('dialog', { name: 'Menu' }) : screen.getByRole('complementary'))
  const form = screen.getByRole('dialog', { name: 'Change password' })
  const typed = within(form).getByLabelText<HTMLInputElement>('Current password')
  fireEvent.change(typed, { target: { value: 'half typed' } })
  act(() => { wide.dispatchEvent(new Event('change')) })
  expect(screen.queryByRole('dialog', { name: 'Menu' })).toBeNull()
  expect(screen.getByRole('dialog', { name: 'Change password' })).toBe(form)
  expect(typed.value).toBe('half typed')
  expect(form.closest('aside, [aria-label=Menu], [class*="lg:hidden"]')).toBeNull()
  click('Cancel', form)
  expect(screen.queryByRole('dialog')).toBeNull()
})

test('copying says how to do it by hand where the browser has no clipboard', async () => {
  const Page = () => { const copy = useCopy(); return <button type="button" onClick={() => copy('key')}>Copy</button> }
  render(<ToastProvider><Page /></ToastProvider>)
  const writeText = vi.fn(async (_: string) => {})
  vi.stubGlobal('navigator', { clipboard: { writeText } })
  click('Copy')
  await waitFor(() => expect(screen.getByRole('status').textContent).toBe('Copied'))
  expect(writeText).toHaveBeenCalledWith('key')
  // As at http://10.213.77.1.
  vi.stubGlobal('navigator', {})
  click('Copy')
  expect((await screen.findByRole('alert')).textContent).toBe('Could not copy. Select the text and copy it yourself.')
})
