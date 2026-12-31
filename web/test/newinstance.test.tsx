import { act, cleanup, fireEvent, screen, waitFor, within } from '@testing-library/react'
import { expect, test, vi } from 'vitest'
import { NewInstancePage } from '../src/pages/NewInstancePage.tsx'
import { nameFor } from '../src/pages/NewInstanceParts.tsx'
import type { App, Detected, Me, ProjectList, Site } from '../src/types.ts'
import { answers, app, developer, developerSites, member, noApp, owner, ownProjects, projects, sites } from './samples.ts'
import { refuse, type Answers } from './server.ts'
import { alertText, button, click, dialog, held, start, type } from './submitting.tsx'

const next: Detected = { kind: 'railpack', technology: 'Next.js', version: '22', buildCommand: 'npm run build', startCommand: 'npm run start', output: '', port: 3000, variables: ['DATABASE_URL', 'API_KEY'] }
const vite: Detected = { kind: 'static', technology: 'React with Vite', version: '22', buildCommand: 'npm run build', startCommand: '', output: 'dist', port: 0, variables: ['VITE_API'] }

async function open(more: Answers = {}, me: Me = owner, draft: string | null = null) {
  const sent = start(<NewInstancePage me={me} draft={draft} />, more)
  await waitFor(() => expect(screen.queryByText('Loading…')).toBeNull())
  return () => sent().map(({ method, path, body }) => [`${method} ${path}`, body] as [string, Record<string, unknown>])
}
const choose = (kind: string) => fireEvent.click(screen.getByLabelText(kind))
const field = (label: string) => screen.getByLabelText<HTMLInputElement>(label, { selector: 'input, select, textarea' })
/** The steps, with what each of them says to somebody who cannot see. */
const steps = () => within(screen.getByRole('list', { name: 'Steps' })).getAllByRole('listitem').map(({ textContent }) => textContent)
/** From an address to the settings of the app. */
async function look(kind: string, repository = 'someone/web') {
  choose(kind)
  type('GitHub repository', repository)
  click('Continue')
  await screen.findByLabelText('Name')
}

const made = { 'POST /projects': { ok: true }, 'PUT /projects/web/app': { ok: true }, 'POST /detect': next }
const limits = { cpu: 2, memoryGB: 2, diskGB: 20 }

test('an empty machine is made with a good and free name only, and then opens', async () => {
  let answer: () => unknown = refuse(400, 'The name extra-2 is reserved')
  const sent = await open({ 'POST /projects': () => answer() })
  choose('Empty machine')
  for (const [name, error] of [['My shop', /^Use lowercase letters/], ['shop', /^The name shop is taken\. shop-2 is free\.$/]] as const) {
    type('Name', name)
    click('Create instance')
    expect(await alertText()).toMatch(error)
    expect(field('Name').getAttribute('aria-invalid')).toBe('true')
  }
  expect(sent()).toEqual([])
  type('Name', 'extra-2')
  expect(screen.queryByRole('alert')).toBeNull()
  type('Operating system', 'debian/13')
  type('CPU', '3')
  // What the server says about the name is at its field too, and the rest is still there.
  click('Create instance')
  expect(await alertText()).toBe('The name extra-2 is reserved')
  expect([field('Name').value, field('CPU').value]).toEqual(['extra-2', '3'])
  answer = () => ({ ok: true })
  type('Name', 'extra')
  click('Create instance')
  await waitFor(() => expect(location.hash).toBe('#projects/extra'))
  expect(sent().at(-1)).toEqual(['POST /projects', { name: 'extra', image: 'debian/13', limits: { ...limits, cpu: 3 } }])
})

test('an app: the VPS looks at the code, and saves a draft before anything is built', async () => {
  const sent = await open({ ...made, 'GET /projects/web/app': { ...noApp, databases: [] }, 'PUT /projects/web/app/databases/postgres': { ok: true } })
  choose('App from GitHub')
  type('GitHub repository', ' https://github.com/someone/Web.git ')
  type('Folder', './site/')
  click('Continue')
  await screen.findByText('Next.js')
  expect(sent()).toEqual([['POST /detect', { repository: 'someone/Web', branch: 'main', folder: 'site', private: false }]])
  expect([field('Name').value, field('Build command').value, field('Port of the app').value]).toEqual(['web', 'npm run build', '3000'])
  // A whole file, a name that the code asks for, and one that nobody fills in.
  click('Paste a .env file')
  type('Text of the .env file', '# secrets\nSECRET="a b"\nLEVEL=info')
  click('Take 2 variables')
  type('Value of API_KEY', 'k')
  fireEvent.click(screen.getByLabelText('PostgreSQL, in the variable DATABASE_URL'))
  click('Deploy')
  await waitFor(() => expect(location.hash).toBe('#projects/web/deployments'))
  const config = { repository: 'someone/Web', branch: 'main', private: false, folder: 'site', kind: 'auto', port: 3000, follow: true, extra: [], buildCommand: '', startCommand: '', version: '' }
  expect(sent().slice(1)).toEqual([
    ['POST /projects', { name: 'web', image: 'ubuntu/26.04', limits }],
    ['PUT /projects/web/app', { ...config, draft: true, env: { API_KEY: 'k', SECRET: 'a b', LEVEL: 'info' } }],
    ['PUT /projects/web/app/databases/postgres', undefined],
    // The values are on the VPS by now, so they are not sent again.
    ['PUT /projects/web/app', { ...config, draft: false, env: { API_KEY: null, SECRET: null, LEVEL: null } }],
  ])
  // And the browser keeps none.
  expect(JSON.stringify([{ ...localStorage }, { ...sessionStorage }])).not.toMatch(/a b|SECRET/)
})

test('only what somebody changes is fixed, and the rest follows the code', async () => {
  const sent = await open(made)
  await look('App from GitHub')
  type('Start command', 'node server.js')
  type('Version of the language', '')
  type('Port of the app', '8080')
  click('Deploy')
  await waitFor(() => expect(location.hash).toBe('#projects/web/deployments'))
  expect(sent().at(-1)![1]).toMatchObject({ buildCommand: '', startCommand: 'node server.js', version: '', port: 8080, env: {} })
})

test('a website without a server is offered as a static site, with what was found', async () => {
  const sent = await open({ 'POST /detect': vite, 'POST /sites': { ok: true } })
  await look('App from GitHub', 'someone/landing')
  click('Make it a static site')
  expect([field('Name').value, field('Build command').value, field('Output folder').value]).toEqual(['landing', 'npm run build', 'dist'])
  type('Value of VITE_API', 'https://api.example.com')
  click('Deploy')
  await waitFor(() => expect(location.hash).toBe('#sites/landing/deployments'))
  expect(sent().slice(1)).toEqual([['POST /sites', { name: 'landing', repository: 'someone/landing', branch: 'main', private: false, command: 'npm run build', output: 'dist', singlePage: true, env: { VITE_API: 'https://api.example.com' } }]])
})

test('a static site that needs a server says so, and what the server refuses stays in the form', async () => {
  const sent = await open({ 'POST /detect': next, 'POST /sites': refuse(409, 'There can be at most 50 static sites on this VPS') })
  await look('Static site')
  screen.getByText(/^This looks like an app with a server of its own/)
  click('Deploy')
  expect(await alertText()).toBe('There can be at most 50 static sites on this VPS')
  screen.getByText('Nothing was made. What you typed is still here.')
  expect(screen.queryByRole('button', { name: /^Delete/ })).toBeNull()
  click('Change something')
  expect(field('Name').value).toBe('web')
  expect(sent()).toHaveLength(2)
})

test('a private repository gets its key first, in a machine that stays when somebody leaves', async () => {
  let isAccepted = false
  const sent = await open({ ...made, 'POST /detect': () => (isAccepted ? next : refuse(400, 'GitHub refuses the key')()), 'GET /projects/web/app': { ...noApp, draft: true, key: 'ssh-ed25519 WEB' } })
  choose('App from GitHub')
  type('GitHub repository', 'someone/web')
  type('Who can see the repository', 'private')
  click('Create it and show the key')
  expect(await screen.findByDisplayValue('ssh-ed25519 WEB')).toBeTruthy()
  expect(sent()).toMatchObject([['POST /projects', { name: 'web' }], ['PUT /projects/web/app', { draft: true, private: true, repository: 'someone/web' }]])
  click('Check the key')
  await screen.findByText('GitHub refuses the key')
  isAccepted = true
  click('Try again')
  await screen.findByText('Next.js')
  expect(sent().at(-1)).toEqual(['POST /detect', { repository: 'someone/web', branch: 'main', folder: '.', private: true, project: 'web' }])
  click('Deploy')
  await waitFor(() => expect(location.hash).toBe('#projects/web/deployments'))
  // The machine is not made again.
  expect(sent().slice(4)).toMatchObject([['PUT /projects/web/app', { draft: true }], ['PUT /projects/web/app', { draft: false }]])
})

test('a private static site is made without a look, and then shows its key', async () => {
  const secret: Site = { ...sites[0]!, name: 'secret', repository: 'someone/secret', deployments: [], live: 0 }
  let list = sites
  const sent = await open({ 'GET /sites': () => list, 'POST /sites': () => { list = [...sites, secret]; return { ok: true } }, 'POST /sites/secret/deploy': { ok: true } })
  choose('Static site')
  type('GitHub repository', 'someone/secret')
  type('Who can see the repository', 'private')
  click('Continue')
  await screen.findByLabelText('Name')
  click('Deploy')
  await screen.findByRole('dialog', { name: 'Deploy key of secret' })
  click('Check and deploy')
  await waitFor(() => expect(location.hash).toBe('#sites/secret/deployments'))
  expect(sent().map(([request]) => request)).toEqual(['POST /sites', 'POST /sites/secret/deploy'])
})

test('a failure halfway says what is there, goes on where it stopped, and can be deleted', async () => {
  let setup: () => unknown = refuse(502, 'The VPS could not make a key')
  const sent = await open({ ...made, 'PUT /projects/web/app': () => setup(), 'DELETE /projects/web': { ok: true } })
  await look('App from GitHub')
  click('Deploy')
  expect(await alertText()).toBe('The VPS could not make a key')
  expect(steps()).toEqual(['Create the machineDone', 'Save the repository and the variablesFailed', 'Start the first deploymentWaits'])
  screen.getByText(/^The machine web is there, and nothing of its app runs yet/)
  click('Change something')
  screen.getByText(/^The machine web is there\. Finish the setup/)
  // Its name cannot change any more.
  expect(screen.queryByLabelText('Name')).toBeNull()
  type('Port of the app', '4000')
  click('Deploy')
  await screen.findByRole('alert')
  click('Delete web')
  type('Type "web" to confirm', 'web')
  click('Delete', dialog())
  await waitFor(() => expect(location.hash).toBe('#instances'))
  expect(sent().at(-1)).toEqual(['DELETE /projects/web', { confirm: 'web' }])
  setup = () => ({ ok: true })
  click('Try again')
  await waitFor(() => expect(location.hash).toBe('#projects/web/deployments'))
  expect(sent().filter(([request]) => request === 'POST /projects')).toHaveLength(1)
  expect(sent().at(-1)![1]).toMatchObject({ port: 4000, draft: false })
})

test('while it works, leaving the page is asked, and the page that was left only says how it went', async () => {
  const wait = held()
  const sent = await open({ ...made, 'POST /projects': wait.answer })
  await look('App from GitHub')
  click('Deploy')
  expect(steps()[0]).toMatch(/^Create the machine.*Working…$/)
  const leave = new Event('beforeunload', { cancelable: true })
  window.dispatchEvent(leave)
  expect(leave.defaultPrevented).toBe(true)
  await act(async () => wait.release())
  await waitFor(() => expect(sent()).toHaveLength(4))
})

test('when the answer to a new machine gets lost, the list says how it went', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  let list: ProjectList = projects, isThere = false
  const extra = { ...projects.projects[1]!, name: 'extra', state: 'other' as const, busy: 'Creating' }
  await open({ 'GET /projects': () => list, 'POST /projects': () => { if (isThere) list = { ...projects, projects: [...projects.projects, extra] }; throw new TypeError('no network') } })
  choose('Empty machine')
  type('Name', 'extra')
  click('Create instance')
  await act(() => vi.advanceTimersByTimeAsync(3000))
  // Nothing came of it.
  expect(await alertText()).toMatch(/Connection to the dashboard lost/)
  isThere = true
  click('Try again')
  await act(() => vi.advanceTimersByTimeAsync(3000))
  expect(location.hash).toBe('')
  list = { ...projects, projects: [...projects.projects, { ...extra, state: 'running', busy: null }] }
  await act(() => vi.advanceTimersByTimeAsync(3000))
  await waitFor(() => expect(location.hash).toBe('#projects/extra'))
})

test('a look at another repository waits for the one before, and only the newest counts', async () => {
  const first = held({ ...next, technology: 'Old one' })
  let isFirst = true
  const sent = await open({ 'POST /detect': () => { if (!isFirst) return next; isFirst = false; return first.answer() } })
  choose('App from GitHub')
  type('GitHub repository', 'someone/old')
  click('Continue')
  await waitFor(() => expect(sent()).toHaveLength(1))
  expect(button('Looking at the code…').disabled).toBe(true)
  type('GitHub repository', 'someone/web')
  click('Continue')
  type('Branch', 'next')
  click('Continue')
  await act(async () => {})
  // The VPS refuses a second look of the same person at the same time.
  expect(sent()).toHaveLength(1)
  await act(async () => first.release())
  await screen.findByText('Next.js')
  expect(screen.queryByText('Old one')).toBeNull()
  expect(sent().slice(1)).toEqual([['POST /detect', { repository: 'someone/web', branch: 'next', folder: '.', private: false }]])
})

test('a look that fails can be tried again, or left out', async () => {
  let answer: () => unknown = refuse(400, 'The VPS is looking into other repositories. Try again in a moment')
  const sent = await open({ 'POST /detect': () => answer() })
  choose('App from GitHub')
  type('GitHub repository', 'someone/web')
  click('Continue')
  await screen.findByText(/^The VPS is looking into other repositories/)
  click('Go on without looking')
  screen.getByText(/^Say below how to build and start it/)
  type('Folder', 'app')
  answer = () => next
  click('Continue')
  await screen.findByText('Next.js')
  expect(sent()).toHaveLength(2)
})

test('a setup that was left goes on with what was saved', async () => {
  const saved: App = { ...app, draft: true, private: false, key: '', live: 0, deployments: [], port: 4000, follow: false, startCommand: 'node x.js' }
  const sent = await open({ 'GET /projects/shop/app': saved, 'POST /detect': next, 'PUT /projects/shop/app': { ok: true } }, owner, 'shop')
  expect([field('GitHub repository').value, screen.queryByLabelText('Empty machine')]).toEqual(['someone/shop', null])
  click('Continue')
  await screen.findByText('Next.js')
  expect([field('Start command').value, field('Port of the app').value]).toEqual(['node x.js', '4000'])
  screen.getByText('PostgreSQL is there already, in the variable DATABASE_URL.')
  click('Deploy')
  await waitFor(() => expect(location.hash).toBe('#projects/shop/deployments'))
  expect(sent().slice(1)).toMatchObject([
    ['PUT /projects/shop/app', { draft: true, startCommand: 'node x.js', follow: false, env: { API_KEY: null } }], ['PUT /projects/shop/app', { draft: false, env: { API_KEY: null } }],
  ])
  cleanup()
  // One that waits for its key begins there.
  await open({ 'GET /projects/shop/app': { ...saved, private: true, key: 'ssh-ed25519 AAAA shop' } }, owner, 'shop')
  screen.getByDisplayValue('ssh-ed25519 AAAA shop')
  cleanup()
  await open({}, owner, 'shop')
  screen.getByText(/^shop runs an app from someone\/shop already/)
  cleanup()
  await open({}, owner, 'nobody')
  screen.getByText(/^There is no instance named nobody/)
})

test('a developer gets what is left, and is told what they cannot make', async () => {
  const their = { 'GET /projects': ownProjects, 'GET /sites': developerSites(), 'POST /projects': { ok: true } }
  const sent = await open(their, developer)
  choose('Empty machine')
  // 4 CPU, of which one is used.
  expect(field('CPU').max).toBe('3')
  type('Name', 'web')
  type('CPU', '4')
  click('Create instance')
  expect(sent()).toEqual([])
  cleanup()
  await open(their, { ...developer, limits: { projects: 3, cpu: 1, memoryGB: 4, diskGB: 60 } })
  // No CPU is left, and a static site needs none.
  expect(['Empty machine', 'App from GitHub', 'Static site'].map(kind => field(kind).disabled)).toEqual([true, true, false])
  cleanup()
  await open({}, member)
  expect(['Empty machine', 'App from GitHub', 'Static site'].map(kind => field(kind).disabled)).toEqual([true, true, true])
})

test('names are suggested from the repository', () => {
  expect([nameFor('https://github.com/someone/My.Shop_API', []), nameFor('someone/shop', ['shop', 'shop-2']), nameFor('someone/123', []), nameFor('', [])]).toEqual(['my-shop-api', 'shop-3', '', ''])
  expect(nameFor(`someone/${'long-'.repeat(12)}`, []).length).toBeLessThanOrEqual(30)
})
