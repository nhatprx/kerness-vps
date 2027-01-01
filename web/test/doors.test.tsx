import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { beforeEach, expect, test, vi } from 'vitest'
import { Login } from '../src/app/Login.tsx'
import { Shell } from '../src/app/Shell.tsx'
import { recall } from '../src/lib.ts'
import { CloudflarePage } from '../src/pages/CloudflarePage.tsx'
import { PeoplePage } from '../src/pages/PeoplePage.tsx'
import { InstancesPage } from '../src/pages/InstancesPage.tsx'
import { NewInstancePage } from '../src/pages/NewInstancePage.tsx'
import { SitePage } from '../src/pages/SitePage.tsx'
import type { Addresses, Person, Progress } from '../src/types.ts'
import { ToastProvider } from '../src/ui/toast.tsx'
import { alerted, button, click, dialog, noDialog, open, row, type } from './owner.tsx'
import { addresses, answers, cloudflare, developer, developerSites, member, newAddresses, noCloudflare, owner, ownProjects, projects, recovery, secret, sites, snapshot } from './samples.ts'
import { FakeSocket, refuse, serve, serveSockets, type Answers } from './server.ts'

// The own addresses of the VPS on the internet: the first run, the page Cloudflare, signing in there, and developers.

beforeEach(serveSockets)
const requestsOf = (sent: () => { method: string; path: string; body: unknown }[]) => sent().map(({ method, path, body }) => (body === undefined ? [`${method} ${path}`] : [`${method} ${path}`, body]))

/** A VPS that changes as the first run goes on. */
function newVps(more: Answers = {}) {
  let own = newAddresses, account = noCloudflare
  const server: Answers = {
    ...answers, 'GET /addresses': () => own, 'GET /cloudflare': () => account,
    'POST /cloudflare/token': () => (account = cloudflare),
    'PUT /addresses/base': () => { own = { ...own, base: 'example.com', doors: addresses.doors }; return { ok: true } },
    'POST /second-step/begin': secret, 'POST /second-step/confirm': () => { own = { ...own, secondStep: true }; return { recovery } },
    'POST /addresses/allowed': () => { own = { ...own, allowed: addresses.allowed.slice(0, 1) }; return { ok: true } },
    'POST /addresses/seen': () => { own = { ...own, isNew: false }; return { ok: true } }, ...more,
  }
  const requests = serve(server)
  render(<ToastProvider><Shell me={owner} onSignOut={() => {}} /></ToastProvider>)
  return () => requests.filter(({ method }) => method !== 'GET')
}
const region = (name: string) => screen.findByRole('region', { name })

test('the first run leads from nothing to both addresses', async () => {
  const sent = newVps()
  await region('Connect Cloudflare')
  type('API token', 'cfat_1')
  click('Connect')
  await region('Your domain')
  click('example.com')
  screen.getByText('vps.example.com')
  click('Use this domain')
  await region('Authenticator app')
  type('Your password', 'my password')
  click('Next')
  await screen.findByRole('img', { name: 'QR code for the authenticator app' })
  expect(screen.getByLabelText('Key for the app').textContent).toBe('JBSW Y3DP EHPK 3PXP JBSW Y3DP EHPK 3PXP')
  type('Code from the app', '123 456')
  click('Check the code')
  const codes = await region('Recovery codes')
  within(codes).getByText(recovery[9]!)
  // They are shown once, so nobody goes on by accident.
  expect(button('Next').disabled).toBe(true)
  expect(screen.queryByRole('button', { name: /later$/i })).toBeNull()
  fireEvent.click(screen.getByLabelText('I have saved them'))
  click('Next')
  await region('Allow your network')
  screen.getByText('203.0.113.5')
  click('Allow this network')
  const done = await region('Your VPS has an address')
  expect(within(done).getAllByRole('link').map(link => link.getAttribute('href'))).toEqual(['https://vps.example.com', 'https://dev.example.com'])
  click('Open the dashboard')
  act(() => FakeSocket.to('/ws/live').onmessage!({ data: JSON.stringify(snapshot) }))
  await screen.findByRole('heading', { name: 'Overview' })
  expect(requestsOf(sent)).toEqual([
    ['POST /cloudflare/token', { token: 'cfat_1' }], ['PUT /addresses/base', { domain: 'example.com', vps: 'vps', dev: 'dev', takeOver: false }],
    ['POST /second-step/begin', { password: 'my password' }], ['POST /second-step/confirm', { code: '123456' }],
    ['POST /addresses/allowed', { name: 'Home', here: true }], ['POST /addresses/seen'],
  ])
})

test('without Cloudflare the first run is at its end, with nothing left to do', async () => {
  const sent = newVps()
  await region('Connect Cloudflare')
  screen.getByText(/needs a domain of your own at Cloudflare.*Without one, everything works on your connected devices\.$/)
  click('Later')
  const end = await region('Without a domain')
  expect(document.activeElement).toBe(screen.getByRole('heading', { name: 'Your VPS is ready' }))
  within(end).getByText(/http:\/\/localhost:8787/)
  expect(screen.queryByRole('list', { name: 'Steps' })).toBeNull()
  expect(screen.queryByText(/later/i)).toBeNull()
  expect(sent()).toEqual([])
  click('Open the dashboard')
  await waitFor(() => expect(requestsOf(sent)).toEqual([['POST /addresses/seen']]))
  act(() => FakeSocket.to('/ws/live').onmessage!({ data: JSON.stringify(snapshot) }))
  await screen.findByRole('heading', { name: 'Overview' })
})

test('with Cloudflare every other step of the first run can wait, and the end says what is left', async () => {
  const sent = newVps({ 'GET /cloudflare': cloudflare })
  for (const step of ['Your domain', 'Authenticator app', 'Allow your network']) { await region(step); click('Later') }
  const end = await region('Almost there')
  expect(within(end).getAllByRole('listitem').map(one => one.textContent)).toEqual(['Later Choose your domain', 'Later Set up the authenticator app', 'Later Allow a network'])
  expect(within(end).queryByRole('link')).toBeNull()
  expect(sent()).toEqual([])
})

test('the first run takes the answer of Cloudflare, and goes on with the domain', async () => {
  location.hash = 'cloudflare/return?code=c&state=abc'
  let account = noCloudflare
  const sent = newVps({ 'GET /cloudflare': () => account, 'POST /cloudflare/finish': () => (account = cloudflare) })
  await region('Your domain')
  expect(requestsOf(sent)).toEqual([['POST /cloudflare/finish', { address: 'http://localhost:8787/cloudflare?code=c&state=abc' }]])
})

test.for([['an old VPS', { ...newAddresses, isNew: false }], ['an answer without it', {}]] as const)('there is no first run on %s', async ([, own]) => {
  serve({ ...answers, 'GET /addresses': own })
  render(<ToastProvider><Shell me={owner} onSignOut={() => {}} /></ToastProvider>)
  act(() => FakeSocket.to('/ws/live').onmessage!({ data: JSON.stringify(snapshot) }))
  await screen.findByText(/^Ubuntu 26\.04 LTS/)
})

test('a domain that is not in the account is said at the field, and a used name can be changed', async () => {
  let answer = refuse(400, 'example.net is not in this Cloudflare account. There are example.com and example.org')
  const sent = open(<CloudflarePage />, { 'GET /addresses': newAddresses, 'PUT /addresses/base': () => answer() })
  await region('Give your VPS an address')
  type('Your domain', 'https://example.net/')
  click('Use this domain')
  expect(await alerted()).toMatch(/^example\.net is not in this Cloudflare account/)
  expect(screen.queryByLabelText('First part for you')).toBeNull()
  answer = refuse(409, 'vps.example.com is used for something else')
  click('example.com')
  expect(screen.queryByRole('alert')).toBeNull()
  click('Use this domain')
  expect(await alerted()).toBe('vps.example.com is used for something else')
  type('First part for you', 'home')
  click('Use this domain')
  await waitFor(() => expect(sent().at(-1)!.body).toEqual({ domain: 'example.com', vps: 'home', dev: 'dev', takeOver: false }))
})

test('names of another VPS are only taken over after a question', async () => {
  const sent = open(<CloudflarePage />, { 'GET /addresses': newAddresses, 'PUT /addresses/base': ({ body }: { body: unknown }) =>
    (body as { takeOver: boolean }).takeOver ? { ok: true } : Response.json({ error: 'Of another VPS', otherVPS: true }, { status: 409 }) })
  await region('Give your VPS an address')
  type('Your domain', 'example.com')
  click('Use this domain')
  click('Use it here', await dialog('Use example.com here?'))
  await waitFor(() => expect(noDialog()).toBeNull())
  expect(sent().map(({ body }) => (body as { takeOver: boolean }).takeOver)).toEqual([false, true])
})

const door: Addresses = { ...addresses, allowed: [{ ...addresses.allowed[0]!, isCurrent: true }, addresses.allowed[1]!] }

test('what would lock out the owner who is at the door is asked first', async () => {
  const sent = open(<CloudflarePage isAtDoor />, { 'GET /addresses': door, 'DELETE /addresses/allowed/a1': { ok: true }, 'PUT /addresses/doors/owner': { ok: true }, 'PUT /addresses/doors/dev': { ok: true } })
  await region('Who can open vps.example.com')
  click('Remove Home')
  const ask = await dialog('Remove Home?')
  within(ask).getByText(/^You are using this address right now\. .*http:\/\/localhost:8787 keeps working/)
  click('Cancel', ask)
  const flip = (name: string) => fireEvent.click(screen.getByRole('switch', { name }))
  flip('vps.example.com is open')
  within(await dialog('Turn off vps.example.com?')).getByText(/^You are using it right now/)
  expect(sent()).toEqual([])
  click('Turn off')
  await waitFor(() => expect(noDialog()).toBeNull())
  flip('dev.example.com is open')
  await waitFor(() => expect(requestsOf(sent)).toEqual([['PUT /addresses/doors/owner', { isOn: false }], ['PUT /addresses/doors/dev', { isOn: false }]]))
})

test('another address is allowed by hand, and this network only while it is not', async () => {
  const sent = open(<CloudflarePage />, { 'POST /addresses/allowed': { ok: true } })
  await region('Who can open vps.example.com')
  expect(screen.queryByRole('button', { name: 'Allow this network' })).toBeNull()
  click('Allow another address')
  type('Address', ' 198.51.100.7 ')
  type('Name', 'Phone')
  click('Allow')
  await waitFor(() => expect(requestsOf(sent)).toEqual([['POST /addresses/allowed', { name: 'Phone', range: '198.51.100.7' }]]))
  await waitFor(() => expect(noDialog()).toBeNull())
})

test('the second step is turned off with password and code', async () => {
  const sent = open(<CloudflarePage />, { 'DELETE /second-step': { ok: true } })
  click('Change', await region('Addresses under example.com'))
  const form = await dialog('Second step')
  type('Your password', 'my password')
  type('Code from the app, or a recovery code', recovery[0]!)
  click('Turn off', form)
  await waitFor(() => expect(requestsOf(sent)).toEqual([['DELETE /second-step', { password: 'my password', code: recovery[0] }]]))
})

async function signIn(more: Answers) {
  const onDone = vi.fn()
  const requests = serve({ 'GET /login': { asksName: true, door: 'dev' }, ...more })
  render(<ToastProvider><Login onDone={onDone} /></ToastProvider>)
  await screen.findByLabelText('Name')
  type('Name', 'dana')
  type('Password', 'my password')
  click('Sign in')
  return { onDone, requests }
}

test('at a door the password is not enough: a code, or a recovery code', async () => {
  let isRight = false
  const { onDone, requests } = await signIn({ 'POST /login': { next: 'code', ticket: 'T1' }, 'POST /login/code': () => (isRight ? { key: 'KEY1' } : refuse(401, 'Wrong code')()) })
  await screen.findByRole('heading', { name: 'Enter your code' })
  expect(recall('vps-key')).toBeNull()
  type('Code from the app', '111 111')
  click('Sign in')
  expect(await alerted()).toBe('Wrong code')
  expect(onDone).not.toHaveBeenCalled()
  isRight = true
  click('No phone? Use a recovery code')
  type('Recovery code', ' k7wq-1000-x2mz ')
  click('Sign in')
  await waitFor(() => expect(onDone).toHaveBeenCalledOnce())
  expect(recall('vps-key')).toBe('KEY1')
  expect(requests.filter(({ path }) => path === '/login/code').map(({ body }) => body)).toEqual([{ ticket: 'T1', code: '111111' }, { ticket: 'T1', code: 'k7wq-1000-x2mz' }])
})

test('after too many wrong codes it starts again with the password', async () => {
  await signIn({ 'POST /login': { next: 'code', ticket: 'T1' }, 'POST /login/code': () => Response.json({ error: 'Too many wrong codes. Sign in again', restart: true }, { status: 401 }) })
  await screen.findByRole('heading', { name: 'Enter your code' })
  type('Code from the app', '111111')
  click('Sign in')
  await screen.findByRole('heading', { name: 'Sign in' })
  expect(screen.getByRole('alert').textContent).toBe('Too many wrong codes. Sign in again')
  expect(screen.getByLabelText<HTMLInputElement>('Password').value).toBe('')
})

test('a member without a second step sets it up, and sees the recovery codes before going on', async () => {
  const { onDone } = await signIn({ 'POST /login': { next: 'setup', ticket: 'T1' }, 'POST /login/setup': secret, 'POST /login/code': { key: 'KEY1', recovery } })
  await screen.findByRole('img', { name: 'QR code for the authenticator app' })
  type('Code from the app', '123456')
  click('Check the code')
  await screen.findByText(recovery[0]!)
  expect(button('Open the dashboard').disabled).toBe(true)
  expect(onDone).not.toHaveBeenCalled()
  fireEvent.click(screen.getByLabelText('I have saved them'))
  click('Open the dashboard')
  expect(onDone).toHaveBeenCalledOnce()
})

test('at the door of the owner there is no Agent Pool, and no first run', async () => {
  location.hash = 'pool'
  serve({ ...answers, 'GET /addresses': { ...addresses, isNew: true } })
  render(<ToastProvider><Shell me={{ ...owner, door: 'owner' }} onSignOut={() => {}} /></ToastProvider>)
  act(() => FakeSocket.to('/ws/live').onmessage!({ data: JSON.stringify(snapshot) }))
  await screen.findByText(/^Agent Pool opens only on your connected devices/)
  expect(screen.queryByRole('link', { name: 'Agent Pool' })).toBeNull()
  expect(screen.queryByTitle('Agent Pool')).toBeNull()
})

test('a developer sees their instances and nothing of the VPS', async () => {
  serve({ 'GET /me': developer, 'GET /projects': ownProjects, 'GET /sites': developerSites(), 'GET /functions': { functions: [], limits: null, used: { count: 0 } }, 'GET /own-domains': [], 'GET /health': [], 'GET /domains': { domains: [], connected: true, error: null }, 'GET /second-step': { isOn: true, left: 1 } })
  render(<ToastProvider><Shell me={developer} onSignOut={() => {}} /></ToastProvider>)
  expect((await row('api')).textContent).toContain('api-8080.example.com')
  expect((await row('shop')).textContent).toContain('Private')
  expect([...new Set(screen.getAllByRole('link').map(link => link.getAttribute('href')))]).toEqual(['#instances', '#keys', '#cloudflare', '#github', '#projects/api', 'https://api.example.com', 'https://api-8080.example.com', '#sites/notes', '#sites/plain', 'https://plain.example.com', '#projects/shop'])
  click('Change password', screen.getByRole('complementary'))
  const form = await dialog('Change password')
  await within(form).findByText(/1 recovery code left\. You can change this on a connected device\.$/)
  expect(within(form).queryByRole('button', { name: 'Change' })).toBeNull()
})

/** The project shop with an address that is this far. */
const shopWith = (...ports: [port: number, address: string, progress?: Progress][]) => {
  const [shop, ...others] = projects.projects
  return { ...projects, projects: [{ ...shop!, isPublic: true, publicPorts: ports.map(([port, address, progress]) => ({ port, address, ...(progress && { progress }) })) }, ...others] }
}

test('a project is published on a port, and its link appears when the address works', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  let list = projects, isTaken = true
  const sent = open(<InstancesPage me={owner} />, {
    'GET /projects': () => list, 'DELETE /projects/shop/public/3000': { ok: true },
    'PUT /projects/shop/public/3000': () => {
      if (isTaken) return refuse(409, 'shop.example.com is already used for something else at Cloudflare')()
      list = shopWith([3000, 'shop.example.com', { state: 'creating' }])
      return { address: 'shop.example.com' }
    }, 'GET /domains': { domains: [], connected: true, error: null },
  })
  click('Publish', await row('shop'))
  const form = await dialog('Publish shop')
  within(form).getByText(/^shop is private now/)
  type('Port', '3000')
  click('Publish', form)
  expect(await alerted()).toBe('shop.example.com is already used for something else at Cloudflare')
  isTaken = false
  click('Publish', form)
  await within(form).findByText(/^Creating the address\. This usually/)
  // A browser looks up a link before anyone opens it.
  expect(screen.queryByRole('link', { name: 'shop.example.com' })).toBeNull()
  list = shopWith([3000, 'shop.example.com', { state: 'late', problem: 'Cloudflare has no certificate for it yet' }])
  await within(form).findByText(/^shop\.example\.com takes longer than usual\. Cloudflare has no certificate for it yet\. The VPS goes on trying/, {}, { timeout: 8000 })
  expect(screen.queryByRole('link', { name: 'shop.example.com' })).toBeNull()
  list = shopWith([3000, 'shop.example.com'])
  await within(form).findByRole('link', { name: 'shop.example.com' }, { timeout: 8000 })
  click('Unpublish port 3000', form)
  await waitFor(() => expect(requestsOf(sent)).toEqual([['PUT /projects/shop/public/3000'], ['PUT /projects/shop/public/3000'], ['DELETE /projects/shop/public/3000']]))
}, 20_000)

test('an address may be opened when only the app is missing, or when the VPS cannot look', async () => {
  open(<InstancesPage me={owner} />, { 'GET /projects': shopWith([3000, 'shop.example.com', { state: 'silent' }], [81, 'shop-81.example.com', { state: 'unchecked' }]) })
  click('Publish', await row('shop'))
  const form = await dialog('Publish shop')
  within(form).getByText(/^shop\.example\.com works, but nothing answers behind it/)
  within(form).getByText(/^The VPS cannot check from its network/)
  expect(within(form).getAllByRole('link').slice(0, 2).map(link => link.textContent)).toEqual(['shop.example.com', 'shop-81.example.com'])
})

test('a new domain is no link in any list', async () => {
  const domains = [{ name: 'new.example.com', project: 'shop', port: 80, progress: { state: 'creating' } }, { name: 'late.example.com', project: 'shop', port: 81, progress: { state: 'late', problem: 'The DNS servers of Cloudflare do not know it yet' } }]
  open(<CloudflarePage />, { 'GET /domains': { domains, connected: true, error: null } })
  expect((await row('new.example.com')).textContent).toContain('Creating…')
  expect((await row('late.example.com')).textContent).toContain('Not working yet')
  expect(screen.queryByRole('link', { name: /^(new|late)\.example/ })).toBeNull()
})

test('without a main domain, Publish leads the owner to the page Cloudflare', async () => {
  open(<InstancesPage me={owner} />, { 'GET /projects': { ...projects, projects: projects.projects.map(one => ({ ...one, address: '' })) } })
  click('Publish', await row('shop'))
  click('Open the page Cloudflare', await dialog('Publish shop'))
  expect(location.hash).toBe('#cloudflare')
})

test('a site is published and unpublished', async () => {
  let list = sites
  const sent = open(<InstancesPage me={owner} />, {
    'GET /sites': () => list, 'DELETE /sites/docs/public': { ok: true },
    'PUT /sites/plain/public': () => { list = sites.map(one => one.name === 'plain' ? { ...one, isPublic: true, progress: { state: 'creating' } } : one); return { address: 'plain.example.com' } },
  })
  const plain = await row('plain')
  expect(plain.textContent).toContain('Private')
  click('Publish', plain)
  await waitFor(async () => expect((await row('plain')).textContent).toContain('plain.example.comCreating the address…'))
  expect(screen.queryByRole('link', { name: 'plain.example.com' })).toBeNull()
  click('Unpublish', await row('docs'))
  click('Unpublish', await dialog('Unpublish docs?'))
  await waitFor(() => expect(requestsOf(sent)).toEqual([['PUT /sites/plain/public'], ['DELETE /sites/docs/public']]))
})

test('a new instance says what is not known about its name', async () => {
  const note = 'Cloudflare could not be asked whether extra.example.com is free. If it is not, Publish will say so'
  open(<NewInstancePage me={owner} />, { 'POST /projects': { ok: true, note } })
  fireEvent.click(await screen.findByLabelText('Empty machine'))
  type('Name', 'extra')
  click('Create instance')
  await screen.findByText(note)
  await waitFor(() => expect(noDialog()).toBeNull())
})

test('the owner sees what a developer has used, and changes what they may', async () => {
  const sent = open(<PeoplePage />, { 'GET /projects': { ...projects, capacity: { ...projects.capacity, cpu: 10, diskGB: 200 } }, 'PUT /people/p4/limits': { ok: true }, 'DELETE /people/p4/second-step': { ok: true } })
  const dana = await row('dana')
  await waitFor(() => expect(dana.textContent).toContain('1 / 3 projects2 / 4 CPU · 2 / 4 GB · 20 / 60 GB disk'))
  click('Limits', dana)
  const form = await dialog('Limits of dana')
  // The projects of the owner, and the limits of dana.
  within(form).getByText(/^This is the most that they can use\. .* The VPS has 10 CPU, /)
  expect(within(form).queryByText(/^With this, /)).toBeNull()
  type('CPU', '7')
  within(form).getByText(/^With this, up to 11 CPU are promised in all, which is more than the VPS has/)
  type('CPU', '6')
  click('Save')
  await waitFor(() => expect(noDialog()).toBeNull())
  click('Reset second step', dana)
  click('Reset', await dialog('Reset the second step of dana?'))
  await waitFor(() => expect(requestsOf(sent)).toEqual([['PUT /people/p4/limits', { projects: 3, cpu: 6, memoryGB: 4, diskGB: 60 }], ['DELETE /people/p4/second-step']]))
  // Nobody without one, and not the owner here.
  expect(within(await row('lan')).queryByRole('button', { name: 'Reset second step' })).toBeNull()
})

test('a new person gets limits to start with, and the owner reads where they sign in', async () => {
  const sent = open(<PeoplePage />, { 'POST /people': { id: 'p9', password: 'first-pass' }, 'PUT /people/p9/rights': { ok: true }, 'PUT /people/p9/site-rights': { ok: true }, 'POST /devices': { file: 'key' } })
  await row('dana')
  click('Add person')
  const form = await dialog('Add person')
  expect(within(form).queryByLabelText('What they do')).toBeNull()
  type('Name', 'kim')
  type('Disk, GB', '50')
  await within(form).findByLabelText('docs (static site)', { selector: 'select' })
  type('shop', 'view')
  type('docs (static site)', 'manage')
  click('Add')
  within(await dialog('Temporary password of kim')).getByText('https://dev.example.com')
  await waitFor(() => expect(sent()).toHaveLength(4))
  expect(requestsOf(sent).slice(0, 3)).toEqual([
    ['POST /people', { name: 'kim', limits: { projects: 2, cpu: 2, memoryGB: 4, diskGB: 50 }, functionLimits: { count: 10, cpu: 1, memoryGB: 1, diskGB: 5 } }],
    ['PUT /people/p9/rights', { shop: 'view' }], ['PUT /people/p9/site-rights', { docs: 'manage' }],
  ])
})

test('static sites count for a person, and are shared like other instances', async () => {
  const people = (answers['GET /people'] as Person[]).map(one => one.name === 'dana' ? { ...one, ownSites: ['docs'], siteRights: { docs: 'manage' as const, plain: 'view' as const } } : one)
  const sent = open(<PeoplePage />, { 'GET /people': people, 'PUT /people/p4/rights': { ok: true }, 'PUT /people/p4/site-rights': { ok: true } })
  const dana = await row('dana')
  await waitFor(() => expect(dana.textContent).toContain('2 / 3 projects2 / 4 CPU · 2 / 4 GB · 21 / 60 GB disk'))
  expect(dana.textContent).toContain('plain (View)')
  expect(dana.textContent).not.toContain('docs (')
  click('Remove', dana)
  within(await dialog('Remove dana?')).getByText(/Their instances \(blog, docs\) keep running and are yours/)
  click('Cancel')
  click('Permissions', dana)
  const form = await dialog('Permissions of dana')
  await within(form).findByLabelText('plain (static site)', { selector: 'select' })
  // What is their own is not a question.
  expect(within(form).queryByLabelText('docs (static site)')).toBeNull()
  type('plain (static site)', '')
  click('Save')
  await waitFor(() => expect(requestsOf(sent)).toEqual([['PUT /people/p4/rights', {}], ['PUT /people/p4/site-rights', {}]]))
})

test('a developer sees of a site only what they may do with it', async () => {
  const sent = open(<InstancesPage me={developer} />, { 'GET /sites': developerSites(), 'GET /domains': { domains: [], connected: true, error: null } })
  const own = await row('notes'), seen = await row('plain')
  const offered = (one: HTMLElement) => within(one).getAllByRole('button').slice(1).map(({ textContent }) => textContent)
  expect(offered(own)).toEqual(['Deploy again', 'Publish', 'Statistics', 'Change', 'Deploy key', 'Delete'])
  expect(offered(seen)).toEqual(['Statistics'])
  expect(button('New instance').disabled).toBe(false)
  expect(sent()).toEqual([])
})

test('the page of a site shows no settings and logs to somebody who may only look', async () => {
  open(<SitePage name="plain" tab="deployments" me={developer} />, { 'GET /sites': developerSites(), 'GET /domains': { domains: [], connected: true, error: null } })
  await screen.findByRole('table', { name: 'Deployments' })
  expect(screen.queryByText('Repository')).toBeNull()
  expect(screen.queryByRole('button', { name: 'Log' })).toBeNull()
  expect(screen.queryByRole('button', { name: 'Open preview' })).toBeNull()
})

test('who has used everything cannot make an instance, and who may have none is not asked', async () => {
  const full = { ...developer, limits: { ...developer.limits!, projects: 2 } }
  open(<InstancesPage me={full} />, { 'GET /projects': ownProjects, 'GET /sites': developerSites() })
  await row('notes')
  expect(button('New instance').disabled).toBe(true)
  screen.getByText(/^You have used what you were given, so there is no room for another instance/)
  cleanup()
  open(<InstancesPage me={member} />, { 'GET /sites': [], 'GET /functions': { functions: [], limits: { count: 0, cpu: 0, memoryGB: 0, diskGB: 0 }, used: { count: 0 } }, 'GET /projects': { ...projects, projects: [] } })
  await screen.findByText('No instance is shared with you yet. Ask the owner of the VPS.')
  expect(screen.queryByRole('button', { name: 'New instance' })).toBeNull()
})
