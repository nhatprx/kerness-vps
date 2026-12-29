import { fireEvent, render, renderHook, screen, waitFor, act } from '@testing-library/react'
import { expect, test, vi } from 'vitest'
import { ConfirmModal, type Confirmation } from '../src/ui/ConfirmModal.tsx'
import { ToastProvider } from '../src/ui/toast.tsx'
import { useAction } from '../src/ui/useAction.ts'

function open(more: Partial<Confirmation> = {}) {
  const action = vi.fn(async () => {})
  const onClose = vi.fn()
  render(<ToastProvider><ConfirmModal confirmation={{ title: 'Delete shop?', text: 'Gone for good.', button: 'Delete', action, ...more }} onClose={onClose} /></ToastProvider>)
  return { action, onClose, button: () => screen.getByRole<HTMLButtonElement>('button', { name: 'Delete' }) }
}

test('runs the action once, and closes after it', async () => {
  const { promise, resolve } = Promise.withResolvers<void>()
  const action = vi.fn(() => promise)
  const { onClose, button } = open({ action })
  fireEvent.click(button())
  expect(button().disabled).toBe(true)
  fireEvent.click(button())
  expect(onClose).not.toHaveBeenCalled()
  resolve()
  await waitFor(() => expect(onClose).toHaveBeenCalledOnce())
  expect(action).toHaveBeenCalledOnce()
})

test('stays open when the action fails, says why, and can try again', async () => {
  const action = vi.fn().mockRejectedValueOnce(new Error('Incus does not answer')).mockResolvedValueOnce(undefined)
  const { onClose, button } = open({ action })
  fireEvent.click(button())
  expect((await screen.findByRole('alert')).textContent).toBe('Incus does not answer')
  expect(onClose).not.toHaveBeenCalled()
  fireEvent.click(button())
  await waitFor(() => expect(onClose).toHaveBeenCalledOnce())
})

test('waits for the exact name when there is one to type', async () => {
  const { action, button } = open({ typeName: 'shop' })
  const field = screen.getByLabelText('Type "shop" to confirm')
  for (const typed of ['', 'sho', 'Shop', 'shop ']) {
    fireEvent.change(field, { target: { value: typed } })
    expect(button().disabled, typed).toBe(true)
  }
  fireEvent.change(field, { target: { value: 'shop' } })
  fireEvent.click(button())
  await waitFor(() => expect(action).toHaveBeenCalledOnce())
})

test('Cancel closes without doing anything', () => {
  const { action, onClose } = open()
  expect(screen.getByRole<HTMLDialogElement>('dialog', { name: 'Delete shop?' }).open).toBe(true)
  fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
  expect(onClose).toHaveBeenCalledOnce()
  expect(action).not.toHaveBeenCalled()
})

test('useAction tells how it went, and shows success only when asked to', async () => {
  const { result } = renderHook(useAction, { wrapper: ToastProvider })
  const run = (work: () => Promise<unknown>, success?: string) => act(() => result.current.run(work, success))
  expect(await run(async () => {})).toBe(true)
  expect(screen.queryByRole('status')).toBeNull()
  expect(await run(async () => {}, 'Saved')).toBe(true)
  expect(screen.getByRole('status').textContent).toBe('Saved')
  expect(await run(async () => { throw new Error('No') }, 'Saved')).toBe(false)
  expect(screen.getByRole('alert').textContent).toBe('No')
  expect(result.current.isPending).toBe(false)
})
