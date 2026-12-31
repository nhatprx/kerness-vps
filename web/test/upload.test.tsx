import { act, fireEvent, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { InstancesPage } from '../src/pages/InstancesPage.tsx'
import { PART } from '../src/pages/Upload.tsx'
import { owner } from './samples.ts'
import { refuse, type Request } from './server.ts'
import { alertText, button, click, dialog, row, start, type } from './submitting.tsx'

afterEach(() => { vi.useRealTimers() })

/** The parts that the server got, as [offset, size, what is said about it]. */
const partsOf = (requests: Request[]) => requests.map(({ path, body }) => {
  const query = new URLSearchParams(path.split('?')[1])
  return [query.get('path'), Number(query.get('offset')), (body as Blob).size, query.has('last'), query.has('replace')]
})
/** Every part has an address of its own, so they are answered here. */
async function open(answer: (request: Request) => unknown = () => ({ ok: true })) {
  const sent = start(<InstancesPage me={owner} />)
  const usual = globalThis.fetch
  const parts: Request[] = []
  vi.stubGlobal('fetch', async (url: string, init: RequestInit = {}) => {
    if (!url.startsWith('/api/projects/shop/files')) return usual(url, init)
    const request = { method: init.method!, path: url, body: init.body }
    parts.push(request)
    const result = await answer(request)
    return result instanceof Response ? result : Response.json(result)
  })
  await screen.findByRole('table', { name: 'Instances' })
  click('Actions for shop')
  click('Upload files')
  return { sent, parts }
}
const choose = (...files: File[]) => fireEvent.change(screen.getByLabelText('Files'), { target: { files } })
/** A file that only says how large it is. */
function large(name: string, size: number) {
  const file = new File([], name)
  Object.defineProperty(file, 'size', { value: size })
  file.slice = (from = 0, to = size) => { const part = new Blob(); Object.defineProperty(part, 'size', { value: Math.min(to, size) - from }); return part }
  return file
}

test('a large file comes in parts, after a question whether it can go there', async () => {
  const { parts } = await open()
  expect(button('Upload', dialog()).disabled).toBe(true)
  choose(large('a b.zip', PART * 2 + 5), large('empty', 0))
  type('Folder in the instance', '/srv//app/')
  click('Upload', dialog())
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  expect(partsOf(parts)).toEqual([
    ['/srv/app/a b.zip', 0, 0, false, false], ['/srv/app/a b.zip', 0, PART, false, false], ['/srv/app/a b.zip', PART, PART, false, false], ['/srv/app/a b.zip', PART * 2, 5, true, false],
    ['/srv/app/empty', 0, 0, false, false], ['/srv/app/empty', 0, 0, true, false],
  ])
  const ids = new Set(parts.map(({ path }) => new URLSearchParams(path.split('?')[1]).get('id')))
  expect([ids.size, [...ids].every(id => /^[0-9a-f]{32}$/.test(id!))]).toEqual([2, true])
  screen.getByText('2 files uploaded to /srv/app')
})

test('a file that is there stays, unless it is to be replaced, and what is done is not sent again', async () => {
  const { parts } = await open(({ path }) => path.includes('there') && !path.includes('replace') ? refuse(409, 'There is a file with this name already')() : { ok: true })
  choose(large('one', 3), large('there', 4))
  click('Upload', dialog())
  expect(await alertText()).toBe('There is a file with this name already')
  expect(parts).toHaveLength(3)
  fireEvent.click(screen.getByLabelText('Replace files that are there already'))
  click('Upload', dialog())
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  expect(partsOf(parts).slice(3)).toEqual([['/root/there', 0, 0, false, true], ['/root/there', 0, 4, true, true]])
})

test('a part is sent again when the connection was lost', async () => {
  let failures = 2
  const { parts } = await open(({ path }) => { if (path.includes('last') && failures-- > 0) { if (failures === 0) return new Response('The connection to the VPS is lost', { status: 502 }); throw new TypeError('no network') } return { ok: true } })
  vi.useFakeTimers()
  choose(large('one', 3))
  click('Upload', dialog())
  await act(() => vi.advanceTimersByTimeAsync(10_000))
  expect(partsOf(parts).map(([, offset, size]) => [offset, size])).toEqual([[0, 0], [0, 3], [0, 3], [0, 3]])
  expect(screen.queryByRole('dialog')).toBeNull()
})

test('closing the window ends the upload, and a project that is off offers none', async () => {
  let release = () => {}
  const { parts } = await open(() => new Promise(resolve => { release = () => resolve({ ok: true }) }))
  choose(large('one', PART * 3))
  click('Upload', dialog())
  await waitFor(() => expect(parts).toHaveLength(1))
  click('Cancel', dialog())
  release()
  await new Promise(resolve => setTimeout(resolve, 20))
  expect(parts).toHaveLength(1)
  click('Actions for blog')
  expect(row('blog').queryByRole('button', { name: 'Upload files' })).toBeNull()
})
