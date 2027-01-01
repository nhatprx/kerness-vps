import { act, render, screen, waitFor, within } from '@testing-library/react'
import { beforeEach, expect, test } from 'vitest'
import { Shell } from '../src/app/Shell.tsx'
import { DevicesPage } from '../src/pages/DevicesPage.tsx'
import type { BrowserList, Snapshot } from '../src/types.ts'
import { ToastProvider } from '../src/ui/toast.tsx'
import { alerted, button, click, dialog, noDialog, open, type } from './owner.tsx'
import { addresses, answers, browsers, emptyAnswers, owner, snapshot } from './samples.ts'
import { FakeSocket, refuse, serve, serveSockets, type Answers } from './server.ts'

beforeEach(serveSockets)

async function devices(more: Answers = {}) {
  const sent = open(<DevicesPage />, more)
  await screen.findByRole('table', { name: 'Devices' })
  return sent
}
const lineOf = (list: string, text: string) => within(screen.getByRole('list', { name: list })).getAllByRole('listitem').find(line => line.textContent.includes(text))!

test('a browser is approved only after its code is compared, and the code goes along', async () => {
  let list: BrowserList = browsers
  const sent = await devices({ 'GET /browsers': () => list, 'POST /browsers/requests/w1': () => { list = { ...browsers, waiting: [] }; return { ok: true } } })
  await screen.findByText('Waiting for your approval')
  expect(lineOf('Waiting browsers', 'KTM-4XP').textContent).toContain('Safari on iPhone203.0.113.5 · asked at 14:05, ends at 14:15')
  click('Approve KTM-4XP')
  const ask = await dialog('Approve this browser?')
  within(ask).getByText('KTM-4XP')
  expect(button('Approve', ask).disabled).toBe(true)
  click('Approve', ask)
  expect(sent()).toEqual([])
  act(() => within(ask).getByRole('checkbox').click())
  type('Name', 'My phone')
  click('Approve', ask)
  await waitFor(() => expect(noDialog()).toBeNull())
  expect(sent()).toEqual([{ method: 'POST', path: '/browsers/requests/w1', body: { code: 'KTM-4XP', name: 'My phone' } }])
  await waitFor(() => expect(screen.queryByText('Waiting for your approval')).toBeNull())
})

test('a request that is over says so and stays open', async () => {
  await devices({ 'POST /browsers/requests/w1': refuse(404, 'This request is over') })
  await screen.findByText('Waiting for your approval')
  click('Approve KTM-4XP')
  const ask = await dialog('Approve this browser?')
  act(() => within(ask).getByRole('checkbox').click())
  click('Approve', ask)
  expect(await alerted()).toBe('This request is over')
})

test('a request is refused, and an approved browser is removed, with a warning for the one in use', async () => {
  const sent = await devices({ 'DELETE /browsers/requests/w1': { ok: true }, 'DELETE /browsers/b1': { ok: true } })
  await screen.findByText('Waiting for your approval')
  click('Refuse KTM-4XP')
  await waitFor(() => expect(sent()).toHaveLength(1))
  within(lineOf('Approved browsers', 'Chrome on Windows')).getByText('This browser')
  click('Remove Chrome on Windows')
  expect((await dialog('Remove Chrome on Windows?')).textContent).toContain('You are signed out at once')
  click('Cancel')
  await waitFor(() => expect(noDialog()).toBeNull())
  click('Remove MacBook')
  click('Remove', await dialog('Remove MacBook?'))
  await waitFor(() => expect(sent().map(({ method, path }) => `${method} ${path}`)).toEqual(['DELETE /browsers/requests/w1', 'DELETE /browsers/b1']))
})

test('without an address on the internet there is nothing about browsers', async () => {
  await devices({ 'GET /addresses': emptyAnswers['GET /addresses']!, 'GET /browsers': { approved: [], waiting: [] } })
  await act(async () => {})
  expect(screen.queryByText('Browsers without a key file')).toBeNull()
  screen.getByText(/^The dashboard opens only on the devices below\. /)
})

test('with one, it says how to add the first', async () => {
  await devices({ 'GET /addresses': addresses, 'GET /browsers': { approved: [], waiting: [] } })
  await screen.findByText('No browser is approved yet.')
  screen.getByText(/^vps\.example\.com opens only in these browsers/)
})

test('every page says that a browser waits, but not the one where it is approved', async () => {
  const show = (hash: string, waitingBrowsers: number) => {
    location.hash = hash
    serve(answers)
    const { unmount } = render(<ToastProvider><Shell me={owner} onSignOut={() => {}} /></ToastProvider>)
    act(() => FakeSocket.to('/ws/live').onmessage!({ data: JSON.stringify({ ...snapshot, waitingBrowsers } satisfies Snapshot) }))
    return unmount
  }
  let unmount = show('events', 2)
  expect((await screen.findByRole('link', { name: 'Look at the page Devices' })).getAttribute('href')).toBe('#devices')
  screen.getByText(/^2 browsers wait for your approval/)
  unmount()
  for (const [hash, count] of [['events', 0], ['devices', 1]] as const) {
    unmount = show(hash, count)
    await waitFor(() => expect(screen.queryByText('Loading…')).toBeNull())
    expect(screen.queryByRole('link', { name: 'Look at the page Devices' }), hash).toBeNull()
    unmount()
  }
})

test('a place is reserved for a browser that is kept out by others', async () => {
  const sent = await devices({ 'POST /browsers/place': { word: 'ABCD-EF23', until: Date.now() + 600_000 } })
  click('Reserve a place')
  await screen.findByText('ABCD-EF23')
  expect(sent()).toEqual([{ method: 'POST', path: '/browsers/place', body: undefined }])
  button('Another word')
})
