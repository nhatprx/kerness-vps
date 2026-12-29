import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { expect, test, vi } from 'vitest'
import { dateTime } from '../src/lib.ts'
import { UpdatePanel } from '../src/pages/UpdatePanel.tsx'
import type { UpdateRun, UpdateState } from '../src/types.ts'
import { ToastProvider } from '../src/ui/toast.tsx'
import { NOW, update } from './samples.ts'
import { refuse, serve, type Answers } from './server.ts'

const nothing: UpdateState = { ...update, offer: null, run: null }
const run = (stage: UpdateRun['stage'], error?: string): UpdateRun => ({ stage, version: '2.0', from: '1.0', at: NOW, error })

async function show(state: UpdateState, more: Answers = {}) {
  const server: Answers = { 'GET /update': state, ...more }
  const requests = serve(server)
  const { container } = render(<ToastProvider><UpdatePanel /></ToastProvider>)
  await screen.findByRole('region', { name: 'Version' })
  return { server, requests, text: () => container.textContent }
}
const button = (name: string) => screen.queryByRole<HTMLButtonElement>('button', { name })

test('nothing to update', async () => {
  const { text } = await show(nothing)
  expect(text()).toContain('This is the newest one')
  expect(button('Update')).toBeNull()
  expect(button('Check now')!.disabled).toBe(false)
})

test('a build for development, that never looked', async () => {
  const { text } = await show({ ...nothing, current: '', checkedAt: null, deployKey: '' })
  expect(text()).toContain('A build for development')
  expect(text()).toContain('Not known yet')
  expect(button('Create deploy key')).toBeTruthy()
  expect(button('Delete key')).toBeNull()
})

test('says why it cannot look for versions, but not while it updates', async () => {
  const { text } = await show({ ...nothing, error: 'GitHub does not know the key' })
  expect(text()).toContain('GitHub does not know the key')
})

test('looks for a version, and shows what it found', async () => {
  const { server, requests, text } = await show(nothing, { 'POST /update/check': { ok: true } })
  server['GET /update'] = update
  fireEvent.click(button('Check now')!)
  await waitFor(() => expect(button('Update')).toBeTruthy())
  expect(text()).toContain('2026.12.30-900')
  expect(text()).toContain('Something new\nSomething better')
  expect(requests.map(({ method, path }) => `${method} ${path}`)).toEqual(['GET /update', 'POST /update/check', 'GET /update'])
})

test('updates to the version that was offered, after asking', async () => {
  const { server, requests, text } = await show(update, { 'POST /update': { ok: true } })
  fireEvent.click(button('Update')!)
  const dialog = within(screen.getByRole('dialog', { name: 'Update to 2026.12.30-900?' }))
  expect(requests).toHaveLength(1)
  server['GET /update'] = { ...update, isRunning: true, error: 'An old error', run: run('starting') }
  fireEvent.click(dialog.getByRole('button', { name: 'Update' }))
  await waitFor(() => expect(text()).toContain('Updating to 2.0. Starting…'))
  expect(requests[1]).toEqual({ method: 'POST', path: '/update', body: { version: '2026.12.30-900' } })
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(text()).not.toContain('An old error')
  expect([button('Update')!.disabled, button('Check now')!.disabled]).toEqual([true, true])
})

test('stays open when the update is refused, because the VPS is busy', async () => {
  await show(update, { 'POST /update': refuse(409, 'A backup is running') })
  fireEvent.click(button('Update')!)
  fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Update' }))
  expect((await screen.findByRole('alert')).textContent).toBe('A backup is running')
  expect(screen.getByRole('dialog')).toBeTruthy()
})

test('follows an update closely, also while the dashboard is away', async () => {
  vi.useFakeTimers()
  const server: Answers = { 'GET /update': { ...update, isRunning: true, run: run('downloading') } }
  const requests = serve(server)
  const { container } = render(<ToastProvider><UpdatePanel /></ToastProvider>)
  const pass = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms))
  await pass(0)
  expect(container.textContent).toContain('Downloading and checking the new version…')
  server['GET /update'] = refuse(502)
  await pass(1500)
  expect(container.textContent).toContain('Updating to 2.0. The dashboard is starting again…')
  server['GET /update'] = { ...nothing, run: run('done') }
  await pass(1500)
  expect(container.textContent).toContain(`Updated from 1.0 to 2.0 on ${dateTime(NOW)}.`)
  // From here on it asks once a minute again. The first time is at once, because the pause has changed.
  await pass(0)
  const before = requests.length
  await pass(59_000)
  expect(requests).toHaveLength(before)
  await pass(1000)
  expect(requests).toHaveLength(before + 1)
})

test.for([
  ['undone', 'did not work, so the VPS went back to 1.0. The new one did not answer.'],
  ['refused', 'did not start, and nothing was changed. The new one did not answer.'],
  ['installing', 'did not end. The log of vps-control-update on the Services page says why.'],
] as const)('an update that ended as "%s"', async ([stage, words]) => {
  // With and without a full stop at the end, the server has both.
  for (const error of ['The new one did not answer', 'The new one did not answer.']) {
    const { text } = await show({ ...nothing, run: run(stage, error) })
    expect(text()).toContain(words)
    expect(text()).not.toContain('..')
    cleanup()
  }
})

test('copies the deploy key, or says how to do it by hand', async () => {
  await show(update)
  const writeText = vi.fn().mockResolvedValueOnce(undefined).mockRejectedValueOnce(new Error('Forbidden'))
  vi.stubGlobal('navigator', { clipboard: { writeText } })
  fireEvent.click(button('Copy key')!)
  await screen.findByText('Copied')
  expect(writeText).toHaveBeenCalledWith('ssh-ed25519 AAAA update')
  fireEvent.click(button('Copy key')!)
  await screen.findByText(/^Could not copy/)
})
