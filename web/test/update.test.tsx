import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { describe, expect, test, vi } from 'vitest'
import { dateTime } from '../src/lib.ts'
import { UpdatePanel } from '../src/pages/UpdatePanel.tsx'
import type { HostPrograms, UpdateRun, UpdateState } from '../src/types.ts'
import { ToastProvider } from '../src/ui/toast.tsx'
import { NOW, update } from './samples.ts'
import { refuse, serve, type Answers } from './server.ts'

const nothing: UpdateState = { ...update, offer: null, run: null, programs: null }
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
  expect(button('Check for updates')!.disabled).toBe(false)
})

test('nobody is asked for a key', async () => {
  const { text } = await show(update)
  expect(text()).not.toMatch(/key|github|repository/i)
})

test('a build for development, that never looked', async () => {
  const { text } = await show({ ...nothing, current: '', checkedAt: null, programs: { isConnected: true, version: '1.0.0', canUpdate: true, run: null } })
  expect(text()).toContain('A build for development')
  expect(text()).toContain('Not known yet')
  expect(button('Update host programs')).toBeNull()
})

test('says why it cannot look for versions, but not while it updates', async () => {
  const { server, text } = await show({ ...nothing, error: 'GitHub does not answer' }, { 'POST /update/check': { ...nothing, error: 'GitHub does not answer' } })
  expect(text()).toContain('GitHub does not answer')
  fireEvent.click(button('Check for updates')!)
  await waitFor(() => expect(button('Check for updates')!.disabled).toBe(false))
  expect(text()).not.toContain('You have the newest version')
  server['GET /update'] = { ...nothing, error: 'GitHub does not answer', isRunning: true, run: run('downloading') }
  server['POST /update/check'] = { ...nothing, error: 'GitHub does not answer' }
  fireEvent.click(button('Check for updates')!)
  await waitFor(() => expect(text()).toContain('Updating to 2.0'))
  expect(text()).not.toContain('GitHub does not answer')
})

test('looks for a version, and shows what it found', async () => {
  const answer = Promise.withResolvers<object>()
  const { server, requests, text } = await show(nothing, { 'POST /update/check': () => answer.promise })
  server['GET /update'] = { ...update, programs: null }
  fireEvent.click(button('Check for updates')!)
  expect(button('Checking…')!.disabled).toBe(true)
  answer.resolve(update)
  await waitFor(() => expect(button('Update')).toBeTruthy())
  await waitFor(() => expect(button('Check for updates')!.disabled).toBe(false))
  expect(text()).toContain('1.2.0')
  expect(text()).toContain('Something new\nSomething better')
  expect(text()).not.toContain('You have the newest version')
  expect(requests.map(({ method, path }) => `${method} ${path}`)).toEqual(['GET /update', 'POST /update/check', 'GET /update'])
})

test('says so when it looked and there is nothing new', async () => {
  await show(nothing, { 'POST /update/check': nothing })
  fireEvent.click(button('Check for updates')!)
  expect((await screen.findByRole('status')).textContent).toBe('You have the newest version')
})

test('a build for development is never called the newest version', async () => {
  const state = { ...nothing, current: '' }
  const { text } = await show(state, { 'POST /update/check': state })
  expect(text()).toContain('Not offered to a build for development')
  fireEvent.click(button('Check for updates')!)
  expect((await screen.findByRole('status')).textContent).toBe('A build for development gets no updates')
})

test('updates to the version that was offered, after asking', async () => {
  const { server, requests, text } = await show({ ...update, programs: null }, { 'POST /update': { ok: true } })
  fireEvent.click(button('Update')!)
  const dialog = within(screen.getByRole('dialog', { name: 'Update to 1.2.0?' }))
  expect(requests).toHaveLength(1)
  server['GET /update'] = { ...update, isRunning: true, error: 'An old error', run: run('starting') }
  fireEvent.click(dialog.getByRole('button', { name: 'Update' }))
  await waitFor(() => expect(text()).toContain('Updating to 2.0. Starting…'))
  expect(requests[1]).toEqual({ method: 'POST', path: '/update', body: { version: '1.2.0' } })
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(text()).not.toContain('An old error')
  expect([button('Update')!.disabled, button('Check for updates')!.disabled]).toEqual([true, true])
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

describe('the programs on the host computer', () => {
  const old: HostPrograms = { isConnected: true, version: '1.0.0', canUpdate: true, run: null }
  const withPrograms = (programs: HostPrograms | null | undefined): UpdateState => ({ ...nothing, programs })
  const fact = () => screen.queryByText('Programs on the host computer')?.nextElementSibling?.textContent

  test.for<[HostPrograms | null | undefined, string | undefined, boolean]>([
    [undefined, undefined, false],
    [null, undefined, false],
    [{ ...old, version: '1.1.0' }, '1.1.0, up to date', false],
    [{ ...old, version: '1.1.0', isConnected: false }, '1.1.0, up to date, not connected now', false],
    [old, '1.0.0', true],
    [{ ...old, version: '' }, 'Version not known', true],
    [{ ...old, isConnected: false }, '1.0.0, not connected now', false],
    [{ ...old, canUpdate: false }, '1.0.0', false],
    [{ ...old, version: '1.2.0' }, '1.2.0, newer than the VPS', false],
    [{ ...old, version: '1.10.0' }, '1.10.0, newer than the VPS', false],
    [{ ...old, version: '1.2.0', run: run('refused', 'It is not newer') }, '1.2.0, newer than the VPS', false],
    [{ ...old, version: '1.1.0-dev.202612300900' }, '1.1.0-dev.202612300900', true],
    [{ ...old, version: '1.1.1-dev.202612300900' }, '1.1.1-dev.202612300900, newer than the VPS', false],
  ])('%o', async ([programs, words, canAsk]) => {
    const { text } = await show(withPrograms(programs))
    expect(fact()).toBe(words)
    expect(!!button('Update host programs')).toBe(canAsk)
    expect(text().includes('Open the newest installer once on that computer')).toBe(programs?.canUpdate === false)
    expect(text()).not.toContain('were not updated')
  })

  test('are asked to look for their new version, without saying which', async () => {
    const { server, requests, text } = await show(withPrograms(old), { 'POST /update/programs': { ok: true } })
    server['GET /update'] = withPrograms({ ...old, run: { ...run('downloading'), at: Date.now() } })
    fireEvent.click(button('Update host programs')!)
    await waitFor(() => expect(text()).toContain('The programs on the host computer are being updated. Downloading and checking the new version…'))
    expect(requests.filter(({ method }) => method !== 'GET')).toEqual([{ method: 'POST', path: '/update/programs', body: undefined }])
    expect(button('Update host programs')).toBeNull()
    // The VPS itself is not busy with it.
    expect(button('Check for updates')).toBeTruthy()
  })

  test('are compared with the VPS as numbers', async () => {
    await show({ ...withPrograms({ ...old, version: '1.9.0' }), current: '1.10.0' })
    expect(fact()).toBe('1.9.0')
    expect(button('Update host programs')).toBeTruthy()
  })

  test('are not followed closely when they are newer than the VPS', async () => {
    vi.useFakeTimers()
    const requests = serve({ 'GET /update': withPrograms({ ...old, version: '1.2.0' }) })
    render(<ToastProvider><UpdatePanel /></ToastProvider>)
    await act(() => vi.advanceTimersByTimeAsync(0))
    await act(() => vi.advanceTimersByTimeAsync(59_000))
    expect(requests).toHaveLength(1)
  })

  test('are followed closely while they are behind', async () => {
    vi.useFakeTimers()
    const server: Answers = { 'GET /update': withPrograms(old) }
    const requests = serve(server)
    const { container } = render(<ToastProvider><UpdatePanel /></ToastProvider>)
    const pass = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms))
    await pass(0)
    server['GET /update'] = withPrograms({ ...old, run: { ...run('installing'), at: Date.now() } })
    await pass(5000)
    expect(container.textContent).toContain('are being updated. Installing the new programs…')
    server['GET /update'] = withPrograms({ ...old, version: '1.1.0', run: run('done') })
    await pass(1500)
    expect(fact()).toBe('1.1.0, up to date')
    await pass(0)
    const before = requests.length
    await pass(59_000)
    expect(requests).toHaveLength(before)
  })

  test('are followed closely also while they restart in the middle of it', async () => {
    vi.useFakeTimers()
    const server: Answers = { 'GET /update': withPrograms({ ...old, isConnected: false, run: { ...run('installing'), at: Date.now() } }) }
    serve(server)
    const { container } = render(<ToastProvider><UpdatePanel /></ToastProvider>)
    const pass = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms))
    await pass(0)
    expect(container.textContent).toContain('are being updated. Installing the new programs…')
    await pass(1500)
    server['GET /update'] = withPrograms({ ...old, version: '1.1.0', run: run('done') })
    await pass(1500)
    expect(fact()).toBe('1.1.0, up to date')
  })

  test.for([
    ['undone', 'did not work, so the old ones are back. It hung.'], ['refused', `were not updated on ${dateTime(NOW)}. It hung.`],
  ] as const)('that ended as "%s" say why, and can be asked again', async ([stage, words]) => {
    const { text } = await show(withPrograms({ ...old, run: run(stage, 'It hung') }))
    expect(text()).toContain(words)
    expect(button('Update host programs')).toBeTruthy()
  })

  test('that were cut off long ago can be asked again', async () => {
    const { text } = await show(withPrograms({ ...old, run: { ...run('installing'), at: Date.now() - 3_600_000 } }))
    expect(text()).not.toContain('are being updated')
    expect(button('Update host programs')).toBeTruthy()
  })
})
