import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import type { ReactNode } from 'react'
import { beforeEach, expect, test, vi } from 'vitest'
import { BackupsPage } from '../src/pages/BackupsPage.tsx'
import { DevicesPage } from '../src/pages/DevicesPage.tsx'
import { DockerPage } from '../src/pages/DockerPage.tsx'
import { HostPage } from '../src/pages/HostPage.tsx'
import { PoolPage } from '../src/pages/PoolPage.tsx'
import { ProjectsPage } from '../src/pages/ProjectsPage.tsx'
import { ServicesPage } from '../src/pages/ServicesPage.tsx'
import { SettingsPage } from '../src/pages/SettingsPage.tsx'
import { SitesPage } from '../src/pages/SitesPage.tsx'
import { TerminalPage } from '../src/pages/TerminalPage.tsx'
import type { BackupState, BackupVersions, Host, Site } from '../src/types.ts'
import { ToastProvider } from '../src/ui/toast.tsx'
import { answers, NOW, owner, pool, projects, settings } from './samples.ts'
import { FakeSocket, refuse, serve, serveSockets, type Answers } from './server.ts'

// What a page shows and sends when the VPS changes, or does not answer, while somebody is using it.

beforeEach(() => { vi.useFakeTimers() })

const pass = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms))
/** `server` can be changed later. `sent` are the requests that change something. */
async function open(page: ReactNode, more: Answers = {}) {
  const server: Answers = { ...answers, ...more }
  const requests = serve(server)
  render(<ToastProvider>{page}</ToastProvider>)
  await pass(0)
  return { server, sent: () => requests.filter(({ method }) => method !== 'GET').map(({ method, path, body }) => [`${method} ${path}`, body]) }
}
const row = (name: string) => screen.getAllByRole('row').find(one => one.textContent.startsWith(name))!
const button = (name: string, place: HTMLElement = document.body) => within(place).getByRole<HTMLButtonElement>('button', { name })
const click = async (name: string, place?: HTMLElement) => { fireEvent.click(button(name, place)); await pass(0) }
const field = (label: string) => screen.getByLabelText<HTMLInputElement>(label, { selector: 'input, select, textarea' })
const type = (label: string, value: string) => fireEvent.change(field(label), { target: { value } })
const actions = (name: string) => within(row(name)).getAllByRole('button').slice(1).map(one => one.textContent)
const figure = (name: string) => screen.getByText(name).parentElement!.textContent

const backups = answers['GET /backups'] as BackupState
const versions = answers['GET /projects/shop/backups'] as BackupVersions

test('Agent Pool that starts again gets a new address, and keeps the one it has while it runs', async () => {
  let passes = 0
  const { server } = await open(<PoolPage />, { 'POST /pool/open': () => ({ url: `http://localhost:8788/?pass=${++passes}` }) })
  const address = () => screen.queryByTitle('Agent Pool')?.getAttribute('src')
  expect(address()).toBe('http://localhost:8788/?pass=1')
  server['GET /pool'] = { ...pool, accounts: 4 }
  await pass(4000)
  expect(address()).toBe('http://localhost:8788/?pass=1')
  server['GET /pool'] = { ...pool, condition: 'starting' }
  await pass(2000)
  expect(address()).toBeUndefined()
  server['GET /pool'] = pool
  await pass(2000)
  expect(address()).toBe('http://localhost:8788/?pass=2')
})

test('the key of a project is shown once, also when the question was closed before it came', async () => {
  const answer = Promise.withResolvers<object>()
  const { sent } = await open(<ProjectsPage me={owner} hasPool />, { 'PUT /projects/blog/pool': () => answer.promise })
  expect(actions('shop')).toContain('Stop using Agent Pool')
  await click('Use Agent Pool', row('blog'))
  const question = screen.getByRole('dialog', { name: 'Use Agent Pool in blog?' })
  await click('Use it', question)
  expect(button('Use it', question).disabled).toBe(true)
  await click('Close', question)
  await act(async () => answer.resolve({ key: 'apd-secret' }))
  await pass(0)
  const text = within(screen.getByRole('dialog', { name: 'Key for blog' })).getByLabelText('Settings to copy').textContent
  expect(JSON.parse(text)).toEqual({ env: { ANTHROPIC_BASE_URL: 'http://localhost:3466', ANTHROPIC_API_KEY: 'apd-secret' } })
  await click('Close', screen.getByRole('dialog'))
  expect(document.body.textContent).not.toContain('apd-secret')
  expect(sent()).toEqual([['PUT /projects/blog/pool', { on: true }]])
})

test('a project stops using Agent Pool after a question, and a refusal is shown', async () => {
  let isRefused = true
  const { sent } = await open(<ProjectsPage me={owner} hasPool />, { 'PUT /projects/shop/pool': () => (isRefused ? refuse(502, 'The key could not be ended')() : { ok: true }) })
  await click('Stop using Agent Pool', row('shop'))
  await click('Stop using it')
  expect(screen.getByRole('alert').textContent).toBe('The key could not be ended')
  isRefused = false
  await click('Stop using it')
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(sent()).toEqual(Array(2).fill(['PUT /projects/shop/pool', { on: false }]))
})

test('projects do not offer Agent Pool when the VPS has none', async () => {
  await open(<ProjectsPage me={owner} />)
  // What uses it already can always stop.
  expect(screen.queryAllByRole('button', { name: /Agent Pool$/ }).map(({ textContent }) => textContent)).toEqual(['Stop using Agent Pool'])
})

test('a site that gets a new deploy key by a change shows it', async () => {
  const [docs, plain] = answers['GET /sites'] as [Site, Site]
  const { server } = await open(<SitesPage me={owner} />, { 'PUT /sites/plain': { ok: true }, 'PUT /sites/docs': { ok: true } })
  await click('Change', row('plain'))
  type('Who can see the repository', 'private')
  server['GET /sites'] = [docs, { ...plain, private: true, key: 'ssh-ed25519 AAAA new' }]
  await click('Save')
  const dialog = screen.getByRole('dialog', { name: 'Deploy key of plain' })
  expect(field('Key').value).toBe('ssh-ed25519 AAAA new')
  await click('Close', dialog)
  await pass(5000)
  // This one keeps its key.
  await click('Change', row('docs'))
  await click('Save')
  expect(screen.queryByRole('dialog')).toBeNull()
})

test('a newer snapshot does not change what is about to be restored', async () => {
  const { server, sent } = await open(<BackupsPage />, { 'POST /projects/shop/restore': { ok: true } })
  await click('Restore', row('shop'))
  type('How', 'back')
  type('Type "shop" to confirm', 'shop')
  server['GET /projects/shop/backups'] = { ...versions, snapshots: [{ name: 'auto-2', createdAt: NOW + 1000, automatic: true }, ...versions.snapshots] }
  await pass(30_000)
  expect(field('Go back to').value).toBe('snapshot auto-1')
  // Once it is gone, nothing else takes its place by itself.
  server['GET /projects/shop/backups'] = { ...versions, snapshots: versions.snapshots.slice(1) }
  await pass(30_000)
  const dialog = screen.getByRole('dialog', { name: 'Restore shop' })
  expect(field('Go back to').value).toBe('')
  within(dialog).getByRole('option', { name: 'Choose a moment' })
  expect(button('Restore', dialog).disabled).toBe(true)
  type('Go back to', 'snapshot mine')
  await click('Restore', dialog)
  expect(sent()).toEqual([['POST /projects/shop/restore', { snapshot: 'mine', as: 'shop', confirm: 'shop' }]])
})

test('Auto-update IP cannot be saved without knowing how it is now', async () => {
  const { sent } = await open(<DevicesPage />, { 'GET /dyndns': refuse(500, 'Broken') })
  await click('Auto-update IP')
  expect(screen.getByRole('alert').textContent).toBe('Broken')
  expect(button('Save').disabled).toBe(true)
  await click('Save')
  expect(sent()).toEqual([])
})

test('after a save the resources follow the VPS again', async () => {
  const host = answers['GET /host'] as Host
  const having = (cpu: number): Host => ({ ...host, status: { ...host.status!, cpu } })
  const { server } = await open(<HostPage machine={null} />, { 'PUT /host': { restarting: false } })
  type('vCPU', '6')
  server['GET /host'] = having(6)
  await click('Save')
  expect(button('Save').disabled).toBe(true)
  server['GET /host'] = having(10)
  await pass(10_000)
  expect(field('vCPU').value).toBe('10')
  expect(button('Save').disabled).toBe(true)
})

test('what is typed while the resources are saved stays', async () => {
  const { promise, resolve } = Promise.withResolvers<unknown>()
  await open(<HostPage machine={null} />, { 'PUT /host': () => promise })
  type('vCPU', '6')
  await click('Save')
  type('vCPU', '7')
  resolve({ restarting: false })
  await pass(0)
  expect(field('vCPU').value).toBe('7')
})

test('a terminal goes on after its connection was lost, until the server has ended it', async () => {
  serveSockets()
  await open(<TerminalPage project={null} />)
  const socket = () => FakeSocket.all.at(-1)!
  const connect = () => act(() => { socket().readyState = FakeSocket.OPEN; socket().onopen!() })
  const query = () => new URL(socket().url).searchParams
  connect()
  const id = query().get('id')
  expect([id!.length, query().has('at')]).toEqual([32, false])
  act(() => socket().onmessage!({ data: new Uint8Array(7).buffer }))
  act(() => socket().onclose!({ code: 1006 }))
  screen.getByText('Connection lost. Trying again')
  await pass(2000)
  expect([FakeSocket.all.length, query().get('id'), query().get('at')]).toEqual([2, id, '7'])
  // Refused, as while the tunnel is still gone.
  act(() => socket().onclose!({ code: 1006 }))
  await pass(2000)
  connect()
  screen.getByText('Connected')
  expect(JSON.parse(socket().sent[0]!)).toMatchObject({ t: 'size' })
  // The server has forgotten the beginning.
  act(() => { socket().onmessage!({ data: '{"at":100}' }); socket().onmessage!({ data: new Uint8Array(5).buffer }) })

  // Nothing at all comes, also not the empty message every 30 seconds.
  const silent = socket()
  await pass(50_000)
  screen.getByText('Connection lost. Trying again')
  expect(silent.closedWith).toBe(4000)
  await pass(2000)
  expect(query().get('at')).toBe('105')
  connect()
  act(() => socket().onclose!({ code: 4404 }))
  screen.getByText('Session closed')
  const count = FakeSocket.all.length
  await pass(60_000)
  expect(FakeSocket.all.length).toBe(count)
})

test('a terminal whose connection does not come back is given up', async () => {
  serveSockets()
  await open(<TerminalPage project="shop" />)
  const first = FakeSocket.all.at(-1)!
  act(() => { first.readyState = FakeSocket.OPEN; first.onopen!() })
  act(() => first.onclose!({ code: 1006 }))
  for (let i = 0; i < 301; i++) {
    await pass(2000)
    act(() => FakeSocket.all.at(-1)!.onclose!({ code: 1006 }))
  }
  screen.getByText('Session closed')
})

test('a long paste reaches the terminal in parts that the server takes', async () => {
  serveSockets()
  await open(<TerminalPage project={null} />)
  const socket = FakeSocket.to('/ws/terminal')
  socket.readyState = FakeSocket.OPEN
  // Of two units each, so that a cut after a fixed number of them would hit the middle of one.
  const text = `a${'😀'.repeat(150_000)}`
  const paste = Object.assign(new Event('paste', { bubbles: true }), { clipboardData: { getData: () => text } })
  fireEvent(document.querySelector('.xterm-helper-textarea')!, paste)
  const parts = socket.sent.map(one => JSON.parse(one) as { t: string; d: string })
  expect(parts.map(({ d }) => d).join('')).toBe(text)
  expect(parts.every(({ t, d }) => t === 'data' && d.isWellFormed())).toBe(true)
  expect(Math.max(...socket.sent.map(one => new TextEncoder().encode(one).length))).toBeLessThan(256 * 1024)
})

test('what crashes again and again can be stopped', async () => {
  const container = { image: 'x', ports: '', cpu: null, mem: null }
  await open(<DockerPage />, { 'GET /containers': [
    { ...container, id: '1', name: 'loop', state: 'restarting', status: 'Restarting (1) 5 seconds ago' }, { ...container, id: '2', name: 'still', state: 'paused', status: 'Up 1 hour (Paused)' },
    { ...container, id: '3', name: 'off', state: 'exited', status: 'Exited (0)' },
  ] })
  expect([actions('loop'), actions('still'), actions('off')]).toEqual([['View log', 'Restart', 'Stop'], ['View log', 'Restart', 'Stop'], ['View log', 'Start']])
})

test('a service that starts again and again is not shown as stopped', async () => {
  const service = (name: string, active: string, sub: string) => ({ name: `${name}.service`, active, sub, description: '' })
  await open(<ServicesPage />, { 'GET /services': [service('off', 'inactive', 'dead'), service('on', 'active', 'running'), service('loop', 'activating', 'auto-restart'), service('slow', 'activating', 'start')] })
  const rows = screen.getAllByRole('row').slice(1)
  expect(rows.map(one => /(Restarting|Starting|Running|Not running)$/.exec(within(one).getAllByRole('cell')[1]!.textContent)?.[0])).toEqual(['Restarting', 'Starting', 'Running', 'Not running'])
  expect(actions('loop')).toEqual(['View log', 'Restart', 'Stop'])
})

test('deleting the token does not save what is typed, and leaves it there', async () => {
  const { hasTelegramToken: _, ...stored } = settings
  const { sent } = await open(<SettingsPage />, { 'PUT /settings': { ...settings, hasTelegramToken: false } })
  type('CPU above', '')
  await click('Delete token')
  expect(sent()).toEqual([['PUT /settings', { ...stored, telegramToken: null }]])
  expect(screen.queryByRole('button', { name: 'Delete token' })).toBeNull()
  expect(field('CPU above').value).toBe('')
})

test('a region that the form does not show is not sent', async () => {
  const { sent } = await open(<BackupsPage />, { 'PUT /backups/place': { password: '' } })
  await click('Outside the VPS')
  await click('Change')
  expect(field('Region').value).toBe('auto')
  type('Service', 'b2')
  expect(screen.queryByLabelText('Region')).toBeNull()
  type('Access key', 'AK')
  type('Secret key', 'SK')
  await click('Connect')
  expect(sent()).toMatchObject([['PUT /backups/place', { region: '' }]])
})

test('the last check of the copies is never in 1970', async () => {
  const place = { ...backups.place!, checkedAt: 0 }
  const { server } = await open(<BackupsPage />, { 'GET /backups': { ...backups, place } })
  await click('Outside the VPS')
  screen.getByText(/^A new check is due\. Every week/)
  server['GET /backups'] = { ...backups, place: { ...place, size: 0 } }
  await pass(3000)
  screen.getByText(/^Not yet\. Every week/)
})

test('snapshots of an unknown size are not counted as 0', async () => {
  const [shop, ...others] = backups.items
  const { server } = await open(<BackupsPage />)
  expect(figure('Snapshots')).toMatch(/^Snapshots3 GB/)
  server['GET /backups'] = { ...backups, items: [{ ...shop!, snapshotSize: null }, ...others] }
  await pass(3000)
  expect(figure('Snapshots')).toMatch(/^Snapshots–/)
})
