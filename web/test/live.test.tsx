import { act, renderHook } from '@testing-library/react'
import { beforeEach, expect, test, vi } from 'vitest'
import { useLive } from '../src/app/useLive.ts'
import { ToastProvider } from '../src/ui/toast.tsx'
import { snapshot } from './samples.ts'
import { FakeSocket, serve, serveSockets } from './server.ts'

const pass = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms))

beforeEach(() => { vi.useFakeTimers(); serveSockets() })

function start() {
  const requests = serve({ 'GET /snapshot': snapshot })
  const { result, unmount } = renderHook(useLive, { wrapper: ToastProvider })
  const send = () => act(() => FakeSocket.to('/ws/live').onmessage!({ data: JSON.stringify(snapshot) }))
  send()
  return { requests, send, unmount, isOnline: () => result.current.isOnline }
}

// A new password closes the connection just before the browser has the cookie of the new session.
test('a closed connection does not lead to the sign-in page at once', async () => {
  const { requests, send, isOnline } = start()
  act(() => FakeSocket.all[0]!.onclose!({ code: 1006 }))
  expect(isOnline()).toBe(false)
  await pass(2900)
  expect(requests).toEqual([])
  expect(FakeSocket.all).toHaveLength(1)
  await pass(100)
  expect(requests.map(({ path }) => path)).toEqual(['/snapshot'])
  expect(FakeSocket.all).toHaveLength(2)
  send()
  expect(isOnline()).toBe(true)
})

test('a connection without any news is taken for lost, although it is still open', async () => {
  const { send, isOnline } = start()
  for (let i = 0; i < 10; i++) { await pass(4000); send() }
  expect(isOnline()).toBe(true)
  expect(FakeSocket.all).toHaveLength(1)
  await pass(15_000)
  expect(isOnline()).toBe(false)
  // The browser may report the end of the old one much later, when there is a new one already.
  expect(FakeSocket.all[0]).toMatchObject({ isClosed: true, onclose: null })
  await pass(3000)
  expect(FakeSocket.all).toHaveLength(2)
  // The new one gets no answer either.
  await pass(18_000)
  expect(FakeSocket.all).toHaveLength(3)
  send()
  expect(isOnline()).toBe(true)
})

test('nothing goes on after signing out', async () => {
  const { requests, unmount } = start()
  unmount()
  await pass(60_000)
  expect(FakeSocket.all).toHaveLength(1)
  expect(FakeSocket.all[0]!.isClosed).toBe(true)
  expect(requests).toEqual([])
})
