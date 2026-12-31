import { cleanup, fireEvent, screen, waitFor, within } from '@testing-library/react'
import { beforeEach, expect, test, vi } from 'vitest'
import { goToCloudflare } from '../src/app/routes.ts'
import { CloudflarePage } from '../src/pages/CloudflarePage.tsx'
import { DevicesPage } from '../src/pages/DevicesPage.tsx'
import { offers } from '../src/pages/DomainParts.tsx'
import { ProjectPage } from '../src/pages/ProjectPage.tsx'
import { StoragePage } from '../src/pages/StoragePage.tsx'
import type { CloudflareState } from '../src/types.ts'
import { alerted, button, click, dialog, held, noDialog, open, row, type } from './owner.tsx'
import { cloudflare, noCloudflare, owner } from './samples.ts'
import { refuse, type Answers } from './server.ts'

const LOGIN = 'https://dash.cloudflare.com/oauth2/auth?state=abc'
const ENDED = 'Cloudflare ended the connection. Connect again on the page Cloudflare. Your domains keep working'
const canSignIn: CloudflareState = { ...noCloudflare, canSignIn: true }

/** The address of the browser: that of a computer with vps-connect, or that of a phone. */
const at = (address: string) => (window as unknown as { happyDOM: { setURL: (url: string) => void } }).happyDOM.setURL(address)
beforeEach(() => at('http://localhost:8787/#cloudflare'))

/** The state changes with what the page sends, as on the server. */
function start(before: CloudflareState, more: Answers = {}) {
  let state = before
  const become = (next: CloudflareState) => () => (state = next)
  const server: Answers = {
    'GET /cloudflare': () => state, 'POST /cloudflare/finish': become(cloudflare), 'POST /cloudflare/token': become({ ...cloudflare, kind: 'token' }),
    'POST /cloudflare/sign-in': { url: LOGIN, returns: location.host === 'localhost:8787' },
    'POST /cloudflare/disconnect': () => { state = canSignIn; return { left: '' } }, ...more,
  }
  const sent = open(<CloudflarePage />, server)
  return () => sent().map(({ method, path, body }) => [`${method} ${path}`, body])
}
const facts = async () => (await screen.findByRole('region', { name: 'Connection' })).textContent

test('Connect leaves for Cloudflare in the same tab', async () => {
  const assign = vi.spyOn(location, 'assign').mockImplementation(() => {})
  const sent = start(canSignIn)
  await screen.findByRole('button', { name: 'Connect with Cloudflare' })
  // What is asked for, and why.
  for (const right of ['Zone: Read', 'DNS: Edit', 'Cloudflare Tunnel: Edit']) screen.getByText(right)
  screen.getByText('The domains below need Cloudflare. They come back by themselves after you connect.')
  click('Connect with Cloudflare')
  await waitFor(() => expect(assign).toHaveBeenCalledWith(LOGIN))
  expect(sent()).toEqual([['POST /cloudflare/sign-in', undefined]])
})

test('what Cloudflare sends back is used once, and does not stay in the address', async () => {
  location.hash = 'cloudflare/return?code=c%2Fd&state=abc'
  const { answer, resolve } = held()
  const sent = start(canSignIn, { 'POST /cloudflare/finish': answer, 'GET /cloudflare': cloudflare })
  screen.getByText('Connecting with Cloudflare…')
  expect(location.hash).toBe('#cloudflare')
  resolve(cloudflare)
  expect(await facts()).toContain('AccountHome, Work')
  screen.getByText('Cloudflare is connected')
  expect(sent()).toEqual([['POST /cloudflare/finish', { address: 'http://localhost:8787/cloudflare?code=c%2Fd&state=abc' }]])
})

test('who came from a form gets back there, but not after giving up', async () => {
  location.hash = 'projects'
  goToCloudflare()
  location.hash = 'cloudflare/return?code=c&state=abc'
  start(canSignIn)
  await waitFor(() => expect(location.hash).toBe('#projects'))
  goToCloudflare()
  cleanup() // as when another page is opened
  start(canSignIn)
  click('Use an API token instead', await screen.findByRole('region', { name: 'Connect Cloudflare' }))
  type('API token', 'cfat_1')
  click('Connect')
  await facts()
  expect(location.hash).toBe('#cloudflare')
})

test('who comes from a form to an account without a domain stays and reads why', async () => {
  location.hash = 'projects'
  goToCloudflare()
  start(noCloudflare, { 'POST /cloudflare/token': { ...cloudflare, zones: [] } })
  await screen.findByLabelText('API token')
  type('API token', 'cfat_1')
  click('Connect')
  await screen.findByText('Cloudflare is connected')
  expect(location.hash).toBe('#cloudflare')
})

test('a sign-in that did not work says why until the next one does', async () => {
  location.hash = 'cloudflare/return?error=access_denied&state=abc'
  start(canSignIn, { 'POST /cloudflare/finish': refuse(400, 'You cancelled at Cloudflare. Nothing changed') })
  await screen.findByText('You cancelled at Cloudflare. Nothing changed')
  click('Use an API token instead')
  type('API token', 'cfat_1')
  click('Connect')
  await facts()
  expect(screen.queryByText('You cancelled at Cloudflare. Nothing changed')).toBeNull()
})

test('on a phone, the address of the last page is pasted', async () => {
  at('http://10.213.77.1/#cloudflare')
  let refused = true
  const sent = start(canSignIn, { 'POST /cloudflare/finish': () => (refused ? refuse(400, 'This sign-in is old. Press Connect again')() : cloudflare) })
  await screen.findByText(/^This is easiest on a computer with vps-connect/)
  click('Connect here anyway')
  // An ordinary link, because phones block a window that a script opens.
  const link = await screen.findByRole('link', { name: 'Open Cloudflare' })
  expect([link.getAttribute('href'), link.getAttribute('target')]).toEqual([LOGIN, '_blank'])
  click('Connect')
  expect(sent()).toHaveLength(1)
  type('Address of the last page', ' http://localhost:8787/cloudflare?code=c&state=abc ')
  click('Connect')
  expect(await alerted()).toBe('This sign-in is old. Press Connect again')
  refused = false
  click('Start again')
  await waitFor(() => expect(screen.getByLabelText<HTMLInputElement>('Address of the last page').value).toBe(''))
  type('Address of the last page', 'localhost:8787/cloudflare?code=d&state=abc')
  click('Connect')
  await screen.findByText('Cloudflare is connected')
  expect(sent().filter(([what]) => what === 'POST /cloudflare/finish').map(([, body]) => body)).toEqual(
    [{ address: 'http://localhost:8787/cloudflare?code=c&state=abc' }, { address: 'localhost:8787/cloudflare?code=d&state=abc' }])
})

test('without an OAuth client, a token is the way, with both pages of Cloudflare', async () => {
  let refused = true
  const sent = start(noCloudflare, { 'GET /cloudflare': () => (refused ? noCloudflare : { ...cloudflare, kind: 'token' }),
    'POST /cloudflare/token': () => (refused ? refuse(400, 'The Cloudflare token is not valid')() : { ...cloudflare, kind: 'token' }) })
  const field = await screen.findByLabelText<HTMLInputElement>('API token')
  expect(field.type).toBe('password')
  expect(screen.getAllByRole('link').slice(0, 2).map(link => link.getAttribute('href'))).toEqual([noCloudflare.tokenPage, noCloudflare.userTokenPage])
  expect(screen.queryByRole('button', { name: /^Connect (with|here)/ })).toBeNull()
  click('Connect')
  expect(sent()).toEqual([])
  type('API token', ' wrong ')
  click('Connect')
  expect(await alerted()).toBe('The Cloudflare token is not valid')
  expect(field.value).toBe(' wrong ')
  refused = false
  click('Connect')
  expect(await facts()).toContain('WithAPI token')
  expect(sent()).toEqual(Array(2).fill(['POST /cloudflare/token', { token: 'wrong' }]))
})

test('an own OAuth client makes signing in possible, and can be removed', async () => {
  let state = noCloudflare
  const sent = start(noCloudflare, { 'GET /cloudflare': () => state, 'PUT /cloudflare/client': ({ body }) => {
    const { id } = body as { id: string }
    return (state = { ...noCloudflare, canSignIn: id !== '', ownClient: id })
  } })
  await screen.findByLabelText('API token')
  click('Use your own OAuth client')
  const form = await dialog('Your own OAuth client')
  within(form).getByText('http://localhost:8787/cloudflare')
  click('Save', form)
  expect(sent()).toEqual([])
  type('Client ID', ' 0123456789abcdef ')
  click('Save', form)
  await screen.findByRole('button', { name: 'Connect with Cloudflare' })
  click('Change OAuth client')
  await dialog('Your own OAuth client')
  expect(screen.getByLabelText<HTMLInputElement>('Client ID').value).toBe('0123456789abcdef')
  type('Client ID', '')
  click('Save')
  await screen.findByLabelText('API token')
  expect(sent().map(([, body]) => body)).toEqual([{ id: '0123456789abcdef' }, { id: '' }])
})

test('shows what leads where, and the domains of all accounts', async () => {
  start(cloudflare)
  const targets = { 'shop.example.com': 'Instance shop, port 3000', 'docs.example.com': 'Static site docs', 'files.example.com': 'Storage', 'agents.example.com': 'Agent Pool',
    'home.example.com': 'Your home, by Auto-update IP, 203.0.113.5' }
  await facts()
  for (const [name, target] of Object.entries(targets)) expect((await row(name)).textContent, name).toContain(target)
  expect((await row('new.example')).textContent).toContain('Not active: pending')
})

test('Repair starts the work, and is not offered without names', async () => {
  const sent = start(cloudflare, { 'POST /cloudflare/repair': { ok: true } })
  await screen.findByRole('button', { name: 'Repair' }).then(one => fireEvent.click(one))
  await screen.findByText(/^The domains are being repaired/)
  expect(sent()).toEqual([['POST /cloudflare/repair', undefined]])
})

test('an ended connection asks to connect again, and keeps the old one until then', async () => {
  const assign = vi.spyOn(location, 'assign').mockImplementation(() => {})
  start({ ...cloudflare, error: ENDED })
  await screen.findByText(ENDED)
  expect(await facts()).toContain('Needs attention')
  click('Connect again')
  button('Connect with Cloudflare')
  click('Cancel')
  await facts()
  click('Connect again')
  click('Connect with Cloudflare')
  await waitFor(() => expect(assign).toHaveBeenCalled())
})

test('a new token takes the place of the old connection', async () => {
  const sent = start({ ...cloudflare, error: ENDED })
  await facts()
  click('Connect again')
  click('Use an API token instead')
  type('API token', 'cfat_2')
  click('Connect')
  await waitFor(async () => expect(await facts()).toContain('WithAPI token'))
  expect(screen.queryByText(ENDED)).toBeNull()
  expect(sent()).toEqual([['POST /cloudflare/token', { token: 'cfat_2' }]])
})

test('disconnecting names what stops, and is confirmed by typing', async () => {
  const sent = start(cloudflare)
  await facts()
  await row('shop.example.com')
  click('Disconnect')
  const ask = await dialog('Disconnect Cloudflare?')
  expect(within(ask).getAllByRole('listitem').map(one => one.textContent)).toEqual(['shop.example.com', 'old.example.com', 'docs.example.com', 'lost.example.com', 'files.example.com', 'agents.example.com', 'vps.example.com', 'dev.example.com'])
  within(ask).getByText(/^Auto-update IP is turned off\..* at home\.example\.com\.$/)
  expect(button('Disconnect', ask).disabled).toBe(true)
  type('Type "disconnect" to confirm', 'disconnect')
  type('The record home.example.com', 'delete')
  click('Disconnect', ask)
  await screen.findByText('Cloudflare is disconnected')
  await waitFor(() => expect(noDialog()).toBeNull())
  button('Connect with Cloudflare')
  expect(sent()).toEqual([['POST /cloudflare/disconnect', { removeDomains: true, removeAddress: true }]])
})

test('what stays at Cloudflare is said on the page, with a link', async () => {
  let state = cloudflare
  const left = 'These records stayed: shop.example.com. Remove them at https://dash.cloudflare.com/?to=/:account/dns. Or https://dash.cloudflare.com/. Not a link: https://evil.example/x'
  const sent = start(cloudflare, { 'GET /cloudflare': () => state, 'GET /domains': { domains: [], connected: false, error: null },
    'POST /cloudflare/disconnect': () => { state = canSignIn; return { left } } })
  await facts()
  expect(screen.queryByRole('button', { name: 'Repair' })).toBeNull()
  await row('home.example.com')
  click('Disconnect')
  // Without domains there is nothing to type, and the record for devices stays unless the owner says so.
  click('Disconnect', await dialog('Disconnect Cloudflare?'))
  const notice = await screen.findByText(/^Cloudflare is disconnected\. These records stayed/)
  expect(notice.textContent).toBe(`Cloudflare is disconnected. ${left}`)
  expect(within(notice).getAllByRole('link').map(link => link.getAttribute('href'))).toEqual(['https://dash.cloudflare.com/?to=/:account/dns', 'https://dash.cloudflare.com/'])
  expect(sent()).toEqual([['POST /cloudflare/disconnect', { removeDomains: false, removeAddress: false }]])
})

test('a refused disconnect keeps everything', async () => {
  start(cloudflare, { 'POST /cloudflare/disconnect': refuse(409, 'new.example.com is in use'), 'GET /domains': { domains: [], connected: true, error: null } })
  await facts()
  click('Disconnect')
  click('Disconnect', await dialog('Disconnect Cloudflare?'))
  expect(await alerted()).toBe('new.example.com is in use')
  await dialog('Disconnect Cloudflare?')
  await facts()
})

test('without a domain at Cloudflare the page says what to do', async () => {
  start({ ...cloudflare, zones: [] }, { 'GET /domains': { domains: [], connected: false, error: null }, 'GET /dyndns': { name: '', ip: '', error: null } })
  await screen.findByText(/^There is no domain in this Cloudflare account yet/)
  await screen.findByText(/^No name leads to this VPS yet/)
})

/** The page, how its form opens, the request, and what else is in it. */
const FORMS = [
  { name: 'an instance', page: <ProjectPage name="shop" tab="domains" me={owner} />, open: async () => { await screen.findByLabelText('Domain') }, field: 'Domain', request: '/projects/shop/domains/new.example.com', body: { port: 3000 }, submit: 'Add domain' },
  { name: 'Storage', page: <StoragePage />, open: async () => { fireEvent.click(await screen.findByRole('button', { name: 'Public' })); await row('files'); click('Add address') }, field: 'Domain', request: '/storage/domains/new.example.com', body: {}, submit: 'Add' },
  { name: 'Auto-update IP', page: <DevicesPage />, open: async () => { click('Auto-update IP'); await waitFor(() => expect(button('Save').disabled).toBe(false)) }, field: 'Domain name', request: '/dyndns', body: { name: 'new.example.com' }, submit: 'Save' },
]

test.for(FORMS)('$name: a name of another VPS is only taken over after a question', async form => {
  const answer = ({ body }: { body: unknown }) => (body as { takeOver: boolean }).takeOver ? { ok: true } : Response.json({ error: 'new.example.com belongs to another VPS', otherVPS: true }, { status: 409 })
  const sent = open(form.page, { [`PUT ${form.request}`]: answer })
  await form.open()
  type(form.field, 'new.example.com')
  if ('port' in form.body) type('Port', '3000')
  click(form.submit)
  let ask = await dialog('Use new.example.com here?')
  expect(screen.queryByRole('alert')).toBeNull()
  // Whoever says no is back in the form, with what was typed.
  click('Cancel', ask)
  await waitFor(() => expect(screen.getByLabelText<HTMLInputElement>(form.field, { selector: 'input' }).value).toBe('new.example.com'))
  click(form.submit)
  ask = await dialog('Use new.example.com here?')
  click('Use it here', ask)
  await screen.findByText(/^((Creating new.example.com|new.example.com is set up)|Auto-update IP is on)/)
  await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Use new.example.com here?' })).toBeNull())
  const request = (takeOver: boolean) => ({ method: 'PUT', path: form.request, body: { ...form.body, takeOver } })
  expect(sent()).toEqual([request(false), request(false), request(true)])
})

test('any other conflict is an error, and does not offer to take the name', async () => {
  const [form] = FORMS
  open(form!.page, { [`PUT ${form!.request}`]: refuse(409, 'new.example.com is in use for something else') })
  await form!.open()
  type('Domain', 'new.example.com')
  type('Port', '3000')
  click('Add domain')
  expect(await alerted()).toBe('new.example.com is in use for something else')
  expect(noDialog()).toBeNull()
})

test('a form that was closed too early still says that the name was not taken', async () => {
  const { answer, resolve } = held()
  const form = FORMS[1]
  open(form!.page, { [`PUT ${form!.request}`]: answer })
  await form!.open()
  type('Domain', 'new.example.com')
  click('Add')
  click('Cancel')
  await waitFor(() => expect(noDialog()).toBeNull())
  resolve(Response.json({ error: 'new.example.com belongs to another VPS', otherVPS: true }, { status: 409 }))
  expect(await alerted()).toBe('new.example.com belongs to another VPS')
  expect(noDialog()).toBeNull()
})

test('a form says when the connection has ended, and offers the domains that can be used', async () => {
  const [form] = FORMS
  open(form!.page, { 'GET /cloudflare': { ...cloudflare, error: ENDED } })
  await form!.open()
  const shown = await screen.findByRole('region', { name: 'Domains of shop' })
  await within(shown).findByText(/^Cloudflare ended the connection/)
  type('Domain', 'blog')
  expect([...shown.querySelectorAll('datalist option')].map(one => one.getAttribute('value'))).toEqual(['blog.example.com', 'blog.example.org'])
  click('Open the page Cloudflare', shown)
  expect(location.hash).toBe('#cloudflare')
})

test('domains are offered so that they go on from what is typed', () => {
  const zones = ['example.com', 'my.site']
  expect(offers('', zones)).toEqual(zones)
  expect(offers('exam', zones)).toEqual(['example.com', 'exam.my.site'])
  expect(offers('shop.ex', zones)).toEqual(['shop.example.com', 'shop.my.site'])
  expect(offers('shop.example.com', zones)).toEqual(['shop.my.site'])
})

test('the page says that Cloudflare is optional, as long as nothing here needs it', async () => {
  const optional = () => screen.queryByText(/^This is optional\./)
  open(<CloudflarePage />, { 'GET /cloudflare': noCloudflare })
  await screen.findByText(/^The domains below need Cloudflare/)
  expect(optional()).toBeNull()
  cleanup()
  open(<CloudflarePage />, { 'GET /cloudflare': noCloudflare, 'GET /domains': { domains: [], connected: false, error: null }, 'GET /dyndns': { name: '', ip: '', error: null } })
  await waitFor(() => expect(optional()).not.toBeNull())
})
