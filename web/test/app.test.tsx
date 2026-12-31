import { cleanup, fireEvent, screen, waitFor, within } from '@testing-library/react'
import { expect, test, vi } from 'vitest'
import { ProjectPage } from '../src/pages/ProjectPage.tsx'
import type { App } from '../src/types.ts'
import { app, developer, member, noApp, owner, projects } from './samples.ts'
import { refuse, type Answers } from './server.ts'
import { alertText, button, click, dialog, row, start, type } from './submitting.tsx'

/** The page of the instance shop, with one of its tabs. */
async function open(tab: string, more: Answers = {}, me = owner) {
  const sent = start(<ProjectPage name="shop" tab={tab} me={me} />, more)
  await screen.findByRole('navigation', { name: 'Parts of shop' })
  return sent
}
const stopped = { ...projects, projects: projects.projects.map(one => ({ ...one, state: 'stopped' as const, usage: null })) }
const tabs = () => within(screen.getByRole('navigation', { name: 'Parts of shop' })).getAllByRole('link').map(({ textContent }) => textContent)
const closed = () => waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
const body = { repository: 'someone/shop', branch: 'main', private: true, folder: '.', kind: 'auto', buildCommand: '', startCommand: 'npm run serve', version: '', port: 3000, follow: true, extra: [], env: { API_KEY: null } }

test('a saved value is never shown, and stays unless somebody replaces it', async () => {
  const sent = await open('variables', { 'PUT /projects/shop/app': { ok: true } })
  const value = screen.getByLabelText<HTMLInputElement>('Value of API_KEY')
  expect([value.value, value.placeholder, button('Save').disabled]).toEqual(['', 'Saved. Type to replace it.', true])
  click('Add variable')
  const names = screen.getAllByLabelText('Name of the variable')
  fireEvent.change(names[1]!, { target: { value: ' LEVEL ' } })
  type('Value of LEVEL', 'info')
  click('Save')
  await waitFor(() => expect(sent()).toEqual([{ method: 'PUT', path: '/projects/shop/app', body: { ...body, env: { API_KEY: null, LEVEL: 'info' } } }]))
  // What was typed is gone from the page.
  await waitFor(() => expect(screen.queryByLabelText('Value of LEVEL')).toBeNull())
  screen.getByText('DATABASE_URL, POSTGRES_URL')
})

test('a change of the app leaves its variables alone', async () => {
  const sent = await open('settings', { 'PUT /projects/shop/app': { ok: true } })
  click('Change the app')
  fireEvent.click(screen.getByLabelText('Deploy each push to this branch by itself'))
  click('Save', dialog())
  await closed()
  expect(sent()).toEqual([{ method: 'PUT', path: '/projects/shop/app', body: { ...body, follow: false } }])
})

test('the page says what visitors see, how long they waited, and why the last one failed', async () => {
  await open('deployments')
  expect(screen.getByText(/Deployment 4 failed: .* within 90 seconds\. The app stays at version 1\./)).toBeTruthy()
  const states = screen.getAllByRole('row').slice(1).map(one => within(one).getAllByRole('cell')[1]!.textContent)
  expect(states).toEqual(['StateFailed', 'StateLive', 'StateReady', 'StateReady'])
  const waited = screen.getAllByRole('row').slice(1).map(one => within(one).getAllByRole('cell')[4]!.textContent)
  expect(waited).toEqual(['Visitors waited–', 'Visitors waitedNone', 'Visitors waited2.3 s', 'Visitors waitedUnder 1 s'])
  click('Open its log')
  expect(await screen.findByText(/The last line/)).toBeTruthy()
})

test('going back asks first, and only versions that are kept can be chosen', async () => {
  const sent = await open('deployments', { 'POST /projects/shop/app/version': { ok: true } })
  const names = (number: number) => within(screen.getAllByRole('row')[5 - number]!).getAllByRole('button').slice(1).map(one => one.textContent)
  expect([names(4), names(3), names(2), names(1)]).toEqual([['Log'], ['Log'], ['Log', 'Go back to this'], ['Log']])
  click('Go back to this', within(screen.getAllByRole('row')[3]!))
  expect(sent()).toEqual([])
  click('Go back', dialog())
  await closed()
  expect(sent()).toEqual([{ method: 'POST', path: '/projects/shop/app/version', body: { version: 2 } }])
})

test('databases', async () => {
  const sent = await open('databases', { 'PUT /projects/shop/app/databases/redis': { ok: true }, 'DELETE /projects/shop/app/databases/postgres': { ok: true } })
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
  await open('settings', { 'DELETE /projects/shop/app': refuse(409, 'The instance is busy') })
  click('Remove the app')
  type('Type "shop" to confirm', 'shop')
  click('Remove', dialog())
  expect(await alertText()).toBe('The instance is busy')
  expect(screen.getByRole('dialog')).toBeTruthy()
})

test('an instance that is stopped offers its start, and nothing that needs it', async () => {
  const sent = await open('databases', { 'GET /projects': stopped, 'GET /projects/shop/app': { ...app, error: 'The instance is stopped' }, 'POST /projects/shop/state': { ok: true } })
  screen.getByText(/^This instance is stopped/)
  expect([screen.queryByRole('button', { name: 'Deploy now' }), button('Add Redis').disabled, tabs().includes('Terminal')]).toEqual([null, true, false])
  fireEvent.click(screen.getAllByRole('button', { name: 'Start' })[0]!)
  await waitFor(() => expect(sent()).toEqual([{ method: 'POST', path: '/projects/shop/state', body: { verb: 'start' } }]))
})

test('the tabs are those that fit what it is and who looks', async () => {
  await open('overview')
  expect(tabs()).toEqual(['Overview', 'Deployments', 'Variables', 'Databases', 'Domains', 'Statistics', 'Terminal', 'Snapshots', 'Settings'])
  expect(screen.getAllByRole('link', { current: 'page' }).map(one => one.getAttribute('href'))).toEqual(['#projects/shop'])
  cleanup()
  // A machine without an app offers one.
  await open('variables', { 'GET /projects/shop/app': noApp })
  expect(tabs()).toEqual(['Overview', 'Databases', 'Domains', 'Statistics', 'Terminal', 'Snapshots', 'Settings'])
  expect(screen.getByRole('link', { name: 'Connect a repository' }).getAttribute('href')).toBe('#instances/new/shop')
  cleanup()
  // Somebody else's, which the owner shares: no names, no snapshots, and no limits or deleting.
  await open('settings', {}, developer)
  expect(tabs()).toEqual(['Overview', 'Deployments', 'Variables', 'Databases', 'Statistics', 'Terminal', 'Settings'])
  expect(screen.getAllByRole('region').map(one => one.getAttribute('aria-label'))).toEqual(['App from GitHub', 'AI coding agent'])
})

test('somebody who may only look gets the overview and the statistics, and the server is not asked for the app', async () => {
  // No answer is there for its app, so a request for it would fail this test.
  await open('settings', { 'GET /projects/shop/app': undefined as unknown as object }, { ...member, rights: { shop: 'view' } })
  expect(tabs()).toEqual(['Overview', 'Statistics'])
  screen.getByRole('region', { name: 'Overview' })
  expect(screen.queryByRole('button', { name: /^(Actions|Deploy|Output)/ })).toBeNull()
})

test('an app whose setup was not finished says so, and leads back to it', async () => {
  await open('deployments', { 'GET /projects/shop/app': { ...app, draft: true, live: 0, deployments: [] } })
  screen.getByText(/^The setup of this app was not finished/)
  expect(tabs()).not.toContain('Deployments')
  expect(screen.getByRole('link', { name: 'Finish the setup' }).getAttribute('href')).toBe('#instances/new/shop')
})

test('what is running is published with a step of its own, at the port of the app', async () => {
  const web = { domains: [], connected: true, error: null }
  await open('overview', { 'GET /domains': web })
  click('Publish', within(screen.getByRole('region', { name: 'Publish' })))
  expect(dialog('Publish shop').getByLabelText<HTMLInputElement>('Port').value).toBe('3000')
  cleanup()
  // With a name there is nothing left to say.
  await open('overview')
  await screen.findByRole('link', { name: 'shop.example.com' })
  expect(screen.queryByRole('region', { name: 'Publish' })).toBeNull()
})

test('the log of a deployment that runs is on the page, and grows', async () => {
  let text = 'Getting the code'
  const [first, ...others] = app.deployments
  await open('deployments', { 'GET /projects/shop/app': { ...app, deployments: [{ ...first!, state: 'building', error: '' }, ...others] }, 'GET /projects/shop/app/log?deployment=4': () => ({ text }) })
  await screen.findByText(/Getting the code/)
  text += '\nBuilding the image'
  await screen.findByText(/Building the image/, {}, { timeout: 8000 })
}, 15_000)

test('an instance that is gone says so', async () => {
  start(<ProjectPage name="nobody" tab="overview" me={owner} />)
  await screen.findByText(/^There is no instance named nobody/)
})

const web = { repository: 'someone/web', branch: 'main', private: true, folder: 'web' }
const docs = { repository: 'someone/docs', branch: 'next', private: false, folder: 'site/docs' }

test('the page lists all repositories, and one of them can be changed or removed', async () => {
  let now: App = { ...app, extra: [web, docs], extraKeys: ['ssh-ed25519 WEB', ''] }
  await open('overview', { 'GET /projects/shop/app': now })
  expect(screen.getAllByRole('listitem').filter(one => one.textContent.startsWith('someone/')).map(one => one.textContent)).toEqual(['someone/shop, main', 'someone/web, main in the folder web', 'someone/docs, next in the folder site/docs'])
  cleanup()
  const sent = await open('settings', { 'GET /projects/shop/app': () => now, 'PUT /projects/shop/app': () => { now = { ...now, extra: [{ ...docs, private: true }], extraKeys: ['ssh-ed25519 DOCS'] }; return { ok: true } } })
  click('Deploy keys')
  expect(dialog().getAllByRole<HTMLTextAreaElement>('textbox').map(({ value }) => value)).toEqual([app.key, 'ssh-ed25519 WEB'])
  click('Cancel', dialog())
  await closed()
  click('Change the app')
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
  await open('settings')
  click('Change the app')
  for (let i = 0; i < 5; i++) click('Add another repository')
  expect(screen.queryByRole('button', { name: 'Add another repository' })).toBeNull()
  click('Remove repository 4')
  expect(button('Add another repository')).toBeTruthy()
})

test('the owner can open the app in the browser without a public address, at the port of the app', async () => {
  const replace = vi.fn()
  vi.stubGlobal('open', () => ({ opener: window, location: { replace }, close: vi.fn() }))
  await open('overview', { [`POST /projects/shop/open/${app.port}`]: { url: 'http://x.localhost:8791/' } })
  click('Open in browser')
  click('Open', dialog())
  await waitFor(() => expect(replace).toHaveBeenCalledWith('http://x.localhost:8791/'))
  cleanup()
  await open('overview', {}, developer)
  expect(screen.queryByRole('button', { name: 'Open in browser' })).toBeNull()
})
