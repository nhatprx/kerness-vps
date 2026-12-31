import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { beforeEach, expect, test } from 'vitest'
import { EventsPage } from '../src/pages/EventsPage.tsx'
import { TerminalPage } from '../src/pages/TerminalPage.tsx'
import type { EventRow } from '../src/types.ts'
import { FakeSocket, serve, serveSockets } from './server.ts'

const events = (first: number, count: number, message: string): EventRow[] =>
  Array.from({ length: count }, (_, i) => ({ id: first - i, ts: 1_767_000_000_000, kind: 'auth', message, ok: true, person: 'minh' }))
const button = (name: string) => screen.getByRole<HTMLButtonElement>('button', { name })

beforeEach(serveSockets)

test('events lead to older ones and back, and can be filtered', async () => {
  const requests = serve({
    'GET /events/people': ['admin', 'minh'], 'GET /events': events(500, 200, 'new'), 'GET /events?before=301': events(300, 10, 'old'),
    'GET /events?person=minh': events(500, 200, 'by minh'), 'GET /events?person=&kind=alert': [], 'GET /events?person=': [],
  })
  render(<EventsPage lastEventId={500} />)
  await waitFor(() => expect(screen.getAllByText('new')).toHaveLength(25))
  expect(button('Newer events').disabled).toBe(true)
  fireEvent.click(button('Older events'))
  await waitFor(() => expect(screen.getAllByText('old')).toHaveLength(10))
  expect(button('Older events').disabled).toBe(true)
  fireEvent.click(button('Newer events'))
  await waitFor(() => expect(screen.getAllByText('new')).toHaveLength(25))

  const choose = (label: string, value: string) => fireEvent.change(screen.getByLabelText(label), { target: { value } })
  fireEvent.click(button('Older events'))
  choose('Person', 'minh') // starts with the newest again
  await waitFor(() => expect(screen.getAllByText('by minh')).toHaveLength(25))
  choose('Person', '-')
  choose('Type', 'alert')
  await screen.findByText('No matching events.')
  expect(requests.at(-1)!.path).toBe('/events?person=&kind=alert')
})

test('a refused terminal is shown as closed', async () => {
  render(<TerminalPage project="shop" />)
  act(() => FakeSocket.to('/ws/projects/shop/terminal').onclose!({ code: 1006 }))
  screen.getByText('Session closed')
})
