import { act, renderHook, waitFor } from '@testing-library/react'
import { expect, test, vi } from 'vitest'
import { api, ApiError, bytes, dateTime, duration, num, openSocket, recall, reloadIfChanged, remember, startSession, time, usePoll } from '../src/lib.ts'
import { FakeSocket, refuse, serve, serveSockets } from './server.ts'

/** An answer that waits until the test gives it. */
function later<T>() {
  const { promise, resolve } = Promise.withResolvers<T>()
  return { promise, give: (value: T) => act(async () => { resolve(value); await promise }) }
}
/** Counts how often the dashboard is told to show the login form. */
function countSignOuts() {
  const heard = vi.fn()
  window.addEventListener('signed-out', heard)
  return heard
}

test('api sends JSON only when there is something to send', async () => {
  const seen: RequestInit[] = []
  vi.stubGlobal('fetch', async (_: string, init: RequestInit) => { seen.push(init); return Response.json({ ok: true }) })
  expect(await api('/a')).toEqual({ ok: true })
  await api('/a', 'PUT', { on: false })
  await api('/a', 'PUT', null)
  expect(seen).toEqual([
    { method: 'GET', headers: {}, signal: expect.any(AbortSignal) },
    { method: 'PUT', headers: { 'content-type': 'application/json' }, body: '{"on":false}' },
    { method: 'PUT', headers: { 'content-type': 'application/json' }, body: 'null' },
  ])
})

test('the key of the session goes with every request and socket, and is in no address', async () => {
  const keys: unknown[] = []
  const requests = serve({ 'POST /login': () => ({ key: 'KEY1' }), 'GET /a': (_, key) => { keys.push(key); return {} }, 'PUT /a': (_, key) => { keys.push(key); return {} } })
  serveSockets()
  await api('/a')
  await startSession('/login', 'POST', { password: 'right' })
  await api('/a')
  await api('/a', 'PUT', {})
  expect(keys).toEqual([null, 'KEY1', 'KEY1'])
  openSocket('/ws/live')
  expect(FakeSocket.all).toMatchObject([{ url: 'ws://localhost:3000/ws/live', protocols: ['vps', 'vps-key.KEY1'] }])
  expect(requests.map(({ path }) => path)).toEqual(['/a', '/login', '/a', '/a'])
  expect(localStorage.getItem('vps-key')).toBe('KEY1')
})

test('a refused sign-in keeps no key', async () => {
  serve({ 'POST /login': refuse(401, 'Wrong password') })
  await expect(startSession('/login', 'POST', {})).rejects.toThrow('Wrong password')
  expect(recall('vps-key')).toBeNull()
})

test('a browser that keeps nothing still has the key until the page is closed', () => {
  const no = () => { throw new DOMException('Forbidden', 'SecurityError') }
  vi.stubGlobal('localStorage', { getItem: no, setItem: no, removeItem: no })
  remember('vps-key', 'KEY1')
  expect(recall('vps-key')).toBe('KEY1')
  remember('vps-key', null)
  expect(recall('vps-key')).toBeNull()
})

test('what was sent just before a new password is sent again with the new key', async () => {
  const heard = countSignOuts()
  const answer = later<unknown>()
  const keys: unknown[] = []
  remember('vps-key', 'OLD')
  serve({ 'PUT /me/password': () => answer.promise, 'POST /a': (_, key) => { keys.push(key); return key === 'NEW' ? { n: 1 } : refuse(401, 'Sign in first')() } })
  const change = startSession('/me/password', 'PUT', {})
  const work = api('/a', 'POST')
  await act(() => new Promise(done => setTimeout(done, 20)))
  await answer.give({ key: 'NEW' })
  await change
  expect(await work).toEqual({ n: 1 })
  expect(keys).toEqual(['OLD', 'NEW'])
  // In another tab, which has kept its key without telling this one.
  keys.length = 0
  remember('vps-key', 'OLD')
  const other = api('/a', 'POST')
  localStorage.setItem('vps-key', 'NEW')
  expect(await other).toEqual({ n: 1 })
  expect(heard).not.toHaveBeenCalled()
  // A session that is over is over, also with the newest key.
  localStorage.setItem('vps-key', 'ENDED')
  await expect(api('/a', 'POST')).rejects.toThrow('Sign in first')
  expect(heard).toHaveBeenCalledOnce()
  expect(recall('vps-key')).toBeNull()
})

test('api passes on the reason of the server, with the status', async () => {
  serve({ 'GET /named': refuse(409, 'Needs a restart'), 'GET /unnamed': refuse(500), 'GET /page': () => new Response('<html>', { status: 502 }) })
  await expect(api('/named')).rejects.toEqual(new ApiError(409, 'Needs a restart', { error: 'Needs a restart' }))
  await expect(api('/named')).rejects.toMatchObject({ status: 409 })
  await expect(api('/unnamed')).rejects.toThrow('Error 500')
  await expect(api('/page')).rejects.toThrow('Error 502')
})

test('api passes on what else comes with an error', async () => {
  serve({ 'PUT /name': () => Response.json({ error: 'Of another VPS', otherVPS: true }, { status: 409 }), 'GET /page': () => new Response('<html>', { status: 502 }) })
  await expect(api('/name', 'PUT')).rejects.toMatchObject({ status: 409, body: { otherVPS: true } })
  await expect(api('/page')).rejects.toMatchObject({ body: {} })
})

test('api says so when the dashboard cannot be reached', async () => {
  vi.stubGlobal('fetch', () => Promise.reject(new TypeError('Failed to fetch')))
  await expect(api('/a')).rejects.toMatchObject({ status: 0, message: 'Connection to the dashboard lost' })
})

test('api gives up on an answer that does not come, but never on a change', async () => {
  const limit = new AbortController()
  const timeout = vi.spyOn(AbortSignal, 'timeout').mockReturnValue(limit.signal)
  const seen: RequestInit[] = []
  vi.stubGlobal('fetch', (_: string, init: RequestInit) => {
    seen.push(init)
    return new Promise((_, reject) => init.signal?.addEventListener('abort', () => reject(new DOMException('Too late', 'TimeoutError'))))
  })
  void api('/a', 'POST')
  expect(seen[0]!.signal).toBeUndefined()
  const answer = expect(api('/a')).rejects.toMatchObject({ status: 0, message: 'Connection to the dashboard lost' })
  // The server itself waits up to 90 seconds for the Windows computer.
  expect(timeout.mock.lastCall![0]).toBeGreaterThan(90_000)
  limit.abort()
  await answer
})

test('api does not take a part of an answer for all of it', async () => {
  vi.stubGlobal('fetch', async () => new Response(new ReadableStream({
    start(body) { body.enqueue(new TextEncoder().encode('[{"name":')); body.error(new TypeError('network error')) },
  })))
  await expect(api('/a')).rejects.toMatchObject({ status: 0, message: 'Connection to the dashboard lost' })
})

test('a refused session signs out, but a wrong password does not', async () => {
  const signedOut = countSignOuts()
  serve({ 'GET /projects': refuse(401, 'Sign in first'), 'POST /login': refuse(401, 'Wrong password'), 'GET /host': refuse(403, 'Not yours') })
  await expect(api('/login', 'POST', {})).rejects.toThrow('Wrong password')
  await expect(api('/host')).rejects.toThrow('Not yours')
  expect(signedOut).not.toHaveBeenCalled()
  await expect(api('/projects')).rejects.toThrow('Sign in first')
  expect(signedOut).toHaveBeenCalledOnce()
})

test('the page loads again only when the server has another version of it', async () => {
  const reload = vi.spyOn(location, 'reload').mockImplementation(() => {})
  const script = document.createElement('script')
  script.type = 'module'
  script.setAttribute('src', '/assets/index-old.js')
  vi.spyOn(document, 'querySelector').mockReturnValue(script)
  const answer = vi.fn()
  vi.stubGlobal('fetch', answer)
  answer.mockResolvedValueOnce(new Response('<script type="module" src="/assets/index-old.js">'))
  await reloadIfChanged()
  // While the new version starts, there is no page yet.
  answer.mockRejectedValueOnce(new TypeError())
  await reloadIfChanged()
  answer.mockResolvedValueOnce(new Response('Bad gateway', { status: 502 }))
  await reloadIfChanged()
  expect(reload).not.toHaveBeenCalled()
  answer.mockResolvedValueOnce(new Response('<script type="module" src="/assets/index-new.js">'))
  await reloadIfChanged()
  expect(reload).toHaveBeenCalledOnce()
})

test('usePoll ignores an answer that a newer one has overtaken', async () => {
  const [first, second] = [later<unknown>(), later<unknown>()]
  const answers = [first, second]
  serve({ 'GET /a': () => answers.shift()!.promise })
  const { result } = renderHook(() => usePoll<{ n: number }>('/a', 60_000))
  await waitFor(() => expect(answers).toHaveLength(1))
  void act(() => { void result.current.reload() })
  await second.give({ n: 2 })
  await waitFor(() => expect(result.current.data).toEqual({ n: 2 }))
  await first.give({ n: 1 })
  await act(() => new Promise(done => setTimeout(done, 20)))
  expect(result.current.data).toEqual({ n: 2 })
})

test('usePoll ignores the answer and the error of an address that it left', async () => {
  const old = later<Response>()
  serve({ 'GET /old': () => old.promise, 'GET /new': { n: 2 } })
  const { result, rerender } = renderHook(({ path }) => usePoll<{ n: number }>(path, 60_000), { initialProps: { path: '/old' } })
  rerender({ path: '/new' })
  await waitFor(() => expect(result.current.data).toEqual({ n: 2 }))
  await old.give(Response.json({ error: 'Too late' }, { status: 500 }))
  await act(() => new Promise(done => setTimeout(done, 20)))
  expect(result.current).toMatchObject({ data: { n: 2 }, error: null })
})

test('usePoll does not show the data or the error of another address', async () => {
  const slow = later<unknown>()
  serve({ 'GET /a': { n: 1 }, 'GET /broken': refuse(500, 'Broken'), 'GET /slow': () => slow.promise })
  const { result, rerender } = renderHook(({ path }) => usePoll<{ n: number }>(path, 60_000), { initialProps: { path: '/a' } })
  await waitFor(() => expect(result.current.data).toEqual({ n: 1 }))
  rerender({ path: '/broken' })
  expect(result.current).toMatchObject({ data: null, error: null })
  await waitFor(() => expect(result.current).toMatchObject({ data: null, error: 'Broken' }))
  rerender({ path: '/slow' })
  expect(result.current).toMatchObject({ data: null, error: null })
  await slow.give({ n: 2 })
  await waitFor(() => expect(result.current).toMatchObject({ data: { n: 2 }, error: null }))
})

test('usePoll keeps the data while there is an error, and asks again after a pause', async () => {
  vi.useFakeTimers()
  const answers = { 'GET /a': { n: 1 } as object }
  const requests = serve(answers)
  const pass = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms))
  const { result, unmount } = renderHook(() => usePoll<{ n: number }>('/a', 5000))
  expect(result.current).toMatchObject({ data: null, error: null })
  await pass(0)
  expect(result.current).toMatchObject({ data: { n: 1 }, error: null })
  answers['GET /a'] = refuse(500, 'Incus does not answer')
  await pass(4999)
  expect(requests).toHaveLength(1)
  await pass(1)
  expect(result.current).toMatchObject({ data: { n: 1 }, error: 'Incus does not answer' })
  answers['GET /a'] = { n: 2 }
  await pass(5000)
  expect(result.current).toMatchObject({ data: { n: 2 }, error: null })
  unmount()
  await pass(20_000)
  expect(requests).toHaveLength(3)
})

test('figures', () => {
  expect(num(1234.56)).toBe('1,235')
  expect(num(1234.56, 1)).toBe('1,234.6')
  expect([0, 1023, 1024, 1536, 1024 ** 2 * 1.5, 1024 ** 3 * 2, 1024 ** 5].map(v => bytes(v))).toEqual(['0 B', '1,023 B', '1 KB', '2 KB', '1.5 MB', '2 GB', '1,024 TB'])
  expect(bytes(1024 ** 3 * 1.56, 0)).toBe('2 GB')
  expect([0, 1, 59, 60, 3599, 3600, 7260, 86_400, 180_000].map(duration)).toEqual(
    ['0 seconds', '1 second', '59 seconds', '1 minute', '59 minutes', '1 hour 0 minutes', '2 hours 1 minute', '1 day 0 hours', '2 days 2 hours'])
})

test('times', () => {
  const at = new Date(2026, 0, 2, 3, 4).getTime()
  expect(time(at)).toBe('03:04')
  expect(dateTime(at)).toBe('02/01/2026, 03:04')
})
