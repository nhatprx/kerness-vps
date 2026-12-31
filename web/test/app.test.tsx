import { cleanup, fireEvent, screen, waitFor, within } from '@testing-library/react'
import { expect, test, vi } from 'vitest'
import { AppPage } from '../src/pages/AppPage.tsx'
import type { App } from '../src/types.ts'
import { app, noApp, ownProjects, projects } from './samples.ts'
import { refuse, type Answers } from './server.ts'
import { alertText, button, click, dialog, row, start, type } from './submitting.tsx'

async function open(more: Answers = {}) {
  const sent = start(<AppPage project="shop" isOwner />, more)
  await screen.findByRole('region', { name: 'Databases' })
  return sent
}
const closed = () => waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
const body = { repository: 'someone/shop', branch: 'main', private: true, folder: '.', kind: 'auto', buildCommand: '', startCommand: 'npm run serve', version: '', port: 3000, follow: true, extra: [], env: { API_KEY: null } }

test('a repository is connected with what people paste made clean, and then its key is shown', async () => {
  let now: App = noApp
  const sent = await open({ 'GET /projects/shop/app': () => now, 'PUT /projects/shop/app': () => { now = { ...app, deployments: [], live: 0, key: 'ssh-ed25519 NEW' }; return { ok: true } } })
  click('Connect a repository')
  type('GitHub repository', ' https://github.com/someone/shop.git ')
  type('Who can see the repository', 'private')
  type('Folder', './api/')
  type('Port of the app', '8000')
  click('Add variable')
  type('Name of the variable', ' API_KEY ')
  type('Value of API_KEY', 'one')
  click('Connect', dialog())
  expect(await screen.findByDisplayValue('ssh-ed25519 NEW')).toBeTruthy()
  expect(sent()).toEqual([{ method: 'PUT', path: '/projects/shop/app', body: { ...body, folder: 'api', port: 8000, env: { API_KEY: 'one' } } }])
})

test('a saved value is never shown, and stays unless somebody replaces it', async () => {
  const sent = await open({ 'PUT /projects/shop/app': { ok: true } })
  click('Actions for shop')
  click('Change')
  const value = screen.getByLabelText<HTMLInputElement>('Value of API_KEY')
  expect([value.value, value.placeholder]).toEqual(['', 'Saved. Type to replace it.'])
  fireEvent.click(screen.getByLabelText('Deploy each push to this branch by itself'))
  click('Save', dialog())
  await closed()
  expect(sent()).toEqual([{ method: 'PUT', path: '/projects/shop/app', body: { ...body, follow: false } }])
})

test('the page says what visitors see, how long they waited, and why the last one failed', async () => {
  await open()
  expect(screen.getByText(/Deployment 4 failed: .* within 90 seconds\. The app stays at version 1\./)).toBeTruthy()
  const states = screen.getAllByRole('row').slice(1).map(one => within(one).getAllByRole('cell')[1]!.textContent)
  expect(states).toEqual(['StateFailed', 'StateLive', 'StateReady', 'StateReady'])
  const waited = screen.getAllByRole('row').slice(1).map(one => within(one).getAllByRole('cell')[4]!.textContent)
  expect(waited).toEqual(['Visitors waited–', 'Visitors waitedNone', 'Visitors waited2.3 s', 'Visitors waitedUnder 1 s'])
  click('Open its log')
  expect(await screen.findByText(/The last line/)).toBeTruthy()
})

test('going back asks first, and only versions that are kept can be chosen', async () => {
  const sent = await open({ 'POST /projects/shop/app/version': { ok: true } })
  const names = (number: number) => within(screen.getAllByRole('row')[5 - number]!).getAllByRole('button').slice(1).map(one => one.textContent)
  expect([names(4), names(3), names(2), names(1)]).toEqual([['Log'], ['Log'], ['Log', 'Go back to this'], ['Log']])
  click('Go back to this', within(screen.getAllByRole('row')[3]!))
  expect(sent()).toEqual([])
  click('Go back', dialog())
  await closed()
  expect(sent()).toEqual([{ method: 'POST', path: '/projects/shop/app/version', body: { version: 2 } }])
})

test('databases', async () => {
  const sent = await open({ 'PUT /projects/shop/app/databases/redis': { ok: true }, 'DELETE /projects/shop/app/databases/postgres': { ok: true } })
  expect(screen.getByText('In the variable DATABASE_URL')).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Add PostgreSQL' })).toBeNull()
  click('Add Redis')
  click('Delete', within(screen.getByRole('region', { name: 'Databases' })))
  expect(button('Delete', dialog()).disabled).toBe(true)
  type('Type "postgres" to confirm', 'postgres')
  click('Delete', dialog())
  await closed()
  expect(sent()).toEqual([{ method: 'PUT', path: '/projects/shop/app/databases/redis', body: undefined }, { method: 'DELETE', path: '/projects/shop/app/databases/postgres', body: { confirm: 'postgres' } }])
})

test('removing the app needs its name, and an error stays in sight', async () => {
  await open({ 'DELETE /projects/shop/app': refuse(409, 'The instance is busy') })
  click('Remove')
  type('Type "shop" to confirm', 'shop')
  click('Remove', dialog())
  expect(await alertText()).toBe('The instance is busy')
  expect(screen.getByRole('dialog')).toBeTruthy()
})

test('a project that is stopped cannot deploy', async () => {
  await open({ 'GET /projects': ownProjects, 'GET /projects/shop/app': { ...app, error: 'The instance is stopped' } })
  await screen.findByText(/This project is stopped/)
  expect([button('Deploy now').disabled, button('Add Redis').disabled]).toEqual([true, true])
  expect(row('Show the price')).toBeTruthy()
})

const web = { repository: 'someone/web', branch: 'main', private: true, folder: 'web' }
const docs = { repository: 'someone/docs', branch: 'next', private: false, folder: 'site/docs' }

test('another repository is added, and only the keys that are new are shown, each with its own page at GitHub', async () => {
  let now: App = noApp
  const sent = await open({
    'GET /projects/shop/app': () => now, 'POST /projects/shop/app/deploy': { ok: true },
    'PUT /projects/shop/app': () => { now = { ...app, extra: [web], extraKeys: ['ssh-ed25519 WEB'] }; return { ok: true } },
  })
  click('Connect a repository')
  type('GitHub repository', 'someone/shop')
  type('Who can see the repository', 'private')
  click('Add another repository')
  type('Its name at GitHub', 'https://github.com/someone/web')
  type('Who can see it', 'private')
  type('Folder for its files', '/web/')
  expect(screen.getByText(/Whoever can push to one of these repositories/)).toBeTruthy()
  click('Connect', dialog())
  expect(await screen.findByDisplayValue('ssh-ed25519 WEB')).toBe(screen.getByLabelText('Key for someone/web'))
  expect(screen.getByLabelText<HTMLTextAreaElement>('Key for someone/shop').value).toBe(app.key)
  expect(dialog().getAllByRole<HTMLAnchorElement>('link').map(({ href }) => href)).toEqual(['https://github.com/someone/shop/settings/keys/new', 'https://github.com/someone/web/settings/keys/new'])
  click('Check and deploy', dialog())
  await closed()
  expect(sent()).toEqual([
    { method: 'PUT', path: '/projects/shop/app', body: { ...body, extra: [web], env: {} } },
    { method: 'POST', path: '/projects/shop/app/deploy', body: undefined },
  ])
})

test('the page lists all repositories, and one of them can be changed or removed', async () => {
  let now: App = { ...app, extra: [web, docs], extraKeys: ['ssh-ed25519 WEB', ''] }
  const sent = await open({ 'GET /projects/shop/app': () => now, 'PUT /projects/shop/app': () => { now = { ...now, extra: [{ ...docs, private: true }], extraKeys: ['ssh-ed25519 DOCS'] }; return { ok: true } } })
  expect(screen.getAllByRole('listitem').slice(0, 3).map(one => one.textContent)).toEqual(['someone/shop, main', 'someone/web, main in the folder web', 'someone/docs, next in the folder site/docs'])
  click('Deploy keys')
  expect(dialog().getAllByRole<HTMLTextAreaElement>('textbox').map(({ value }) => value)).toEqual([app.key, 'ssh-ed25519 WEB'])
  click('Cancel', dialog())
  await closed()
  click('Change')
  click('Remove someone/web')
  expect(screen.getByLabelText<HTMLInputElement>('Its name at GitHub').value).toBe('someone/docs')
  type('Who can see it', 'private')
  click('Save', dialog())
  // The key of the main one is at GitHub already.
  expect(await screen.findByDisplayValue('ssh-ed25519 DOCS')).toBeTruthy()
  expect(screen.queryByDisplayValue(app.key)).toBeNull()
  expect(dialog().getByText(/can read someone\/docs, and nothing else/)).toBeTruthy()
  expect(sent()).toEqual([{ method: 'PUT', path: '/projects/shop/app', body: { ...body, extra: [{ ...docs, private: true }] } }])
})

test('there is an end to how many repositories can be added', async () => {
  await open()
  click('Change')
  for (let i = 0; i < 5; i++) click('Add another repository')
  expect(screen.queryByRole('button', { name: 'Add another repository' })).toBeNull()
  click('Remove repository 4')
  expect(button('Add another repository')).toBeTruthy()
})

test('without a public address the owner can open the app in the browser, and somebody else is told what is missing', async () => {
  const lists = { ...projects, projects: projects.projects.map(one => ({ ...one, address: '' })) }
  const replace = vi.fn()
  vi.stubGlobal('open', () => ({ opener: window, location: { replace }, close: vi.fn() }))
  const more = { 'GET /projects': lists, [`POST /projects/shop/open/${app.port}`]: { url: 'http://x.localhost:8791/' } }
  await open(more)
  await screen.findByText(/Others can see it when the VPS has a domain/)
  click('Open in browser')
  click('Open', dialog())
  await waitFor(() => expect(replace).toHaveBeenCalledWith('http://x.localhost:8791/'))
  cleanup()
  start(<AppPage project="shop" />, more)
  await screen.findByText(/Others can see it when the VPS has a domain/)
  expect(screen.queryByRole('button', { name: 'Open in browser' })).toBeNull()
})
