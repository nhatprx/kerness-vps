import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { expect, test, vi } from 'vitest'
import { placeBefore } from '../src/app/routes.ts'
import { InstancesPage } from '../src/pages/InstancesPage.tsx'
import { SitePage } from '../src/pages/SitePage.tsx'
import type { DomainState, Site } from '../src/types.ts'
import { answers, noCloudflare, owner } from './samples.ts'
import { refuse, type Answers } from './server.ts'
import { alertText, button, click, dialog, held, row, start, type } from './submitting.tsx'

const [docs, plain] = answers['GET /sites'] as [Site, Site]
const web = answers['GET /domains'] as DomainState

async function open(more: Answers = {}) {
  const sent = start(<InstancesPage me={owner} />, more)
  await screen.findByRole('table', { name: 'Instances' })
  // Domains come with a request of their own.
  await screen.findByRole('link', { name: 'docs.example.com' })
  return sent
}
/** The page of the site docs, with one of its tabs. */
async function openPage(tab: string, more: Answers = {}) {
  const sent = start(<SitePage name="docs" tab={tab} me={owner} />, more)
  await screen.findByRole('navigation', { name: 'Parts of docs' })
  return sent
}
const closed = () => waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())

test('a change sends no value of a variable, and all of them stay', async () => {
  const sent = await open({ 'PUT /sites/docs': { ok: true } })
  click('Change', row('docs'))
  expect(screen.queryByLabelText('Value of VITE_API')).toBeNull()
  click('Save')
  await closed()
  expect(sent()).toEqual([{ method: 'PUT', path: '/sites/docs', body: {
    name: 'docs', repository: 'someone/docs', branch: 'main', private: true, command: 'npm run build', output: 'dist', singlePage: false, env: { VITE_API: null },
  } }])
})

test('a stored variable is replaced or removed in a tab of its own', async () => {
  const sent = await openPage('variables', { 'PUT /sites/docs': { ok: true } })
  type('Value of VITE_API', 'new')
  type('Value of VITE_API', '')
  // That is as it was.
  expect(button('Save').disabled).toBe(true)
  type('Value of VITE_API', 'new')
  click('Save')
  await waitFor(() => expect(screen.getByLabelText<HTMLInputElement>('Value of VITE_API').value).toBe(''))
  click('Remove VITE_API')
  click('Save')
  await waitFor(() => expect(sent()).toHaveLength(2))
  expect(sent().map(({ body }) => (body as { env: object }).env)).toEqual([{ VITE_API: 'new' }, {}])
  expect(sent()[0]).toMatchObject({ method: 'PUT', path: '/sites/docs', body: { name: 'docs', repository: 'someone/docs', command: 'npm run build', output: 'dist', private: true } })
})

test('a refused change stays open', async () => {
  await open({ 'PUT /sites/docs': refuse(400, 'That branch does not exist') })
  click('Change', row('docs'))
  type('Branch', 'nope')
  click('Save')
  expect(await alertText()).toBe('That branch does not exist')
  expect(dialog('Change docs').getByLabelText<HTMLInputElement>('Branch').value).toBe('nope')
})

test('a site is deleted only after its name is typed', async () => {
  const sent = await open({ 'DELETE /sites/docs': refuse(409, 'It is building') })
  click('Delete', row('docs'))
  const question = dialog('Delete instance docs?')
  click('Delete', question)
  type('Type "docs" to confirm', 'doc')
  click('Delete', question)
  expect(sent()).toEqual([])
  type('Type "docs" to confirm', 'docs')
  click('Delete', question)
  expect(await alertText()).toBe('It is building')
  dialog('Delete instance docs?')
  expect(sent()).toEqual([{ method: 'DELETE', path: '/sites/docs', body: { confirm: 'docs' } }])
})

test('Deploy again asks once, and says what went wrong', async () => {
  const sent = await open({ 'POST /sites/plain/deploy': refuse(502, 'GitHub did not answer in time') })
  click('Deploy again', row('plain'))
  expect(await alertText()).toBe('GitHub did not answer in time')
  expect(sent()).toEqual([{ method: 'POST', path: '/sites/plain/deploy', body: undefined }])
})

test('a domain of a site is added without a port, and is blocked while busy', async () => {
  const wait = held()
  const sent = await openPage('domains', { 'PUT /sites/docs/domains/www.example.com': wait.answer })
  type('Domain', 'http://WWW.example.com/')
  click('Add domain')
  expect(button('Add domain').disabled).toBe(true)
  expect(button('Remove').disabled).toBe(true)
  wait.release()
  await screen.findByText('Creating www.example.com')
  // The form is there for the next one.
  expect(screen.getByLabelText<HTMLInputElement>('Domain').value).toBe('')
  expect(sent()).toEqual([{ method: 'PUT', path: '/sites/docs/domains/www.example.com', body: { takeOver: false } }])
})

test('a refused domain stays typed, and a domain is removed from its own site', async () => {
  const sent = await openPage('domains', {
    'PUT /sites/docs/domains/taken.example.com': refuse(409, 'That domain is in use'),
    'DELETE /sites/docs/domains/docs.example.com': { ok: true },
  })
  type('Domain', 'taken.example.com')
  click('Add domain')
  expect(await alertText()).toBe('That domain is in use')
  expect(screen.getByLabelText<HTMLInputElement>('Domain').value).toBe('taken.example.com')
  click('Remove')
  await screen.findByText('docs.example.com is removed')
  expect(sent().at(-1)).toEqual({ method: 'DELETE', path: '/sites/docs/domains/docs.example.com', body: undefined })
})

test('the first domain needs Cloudflare, and the way there is offered instead of the form', async () => {
  await openPage('domains', { 'GET /domains': { ...web, domains: [] }, 'GET /cloudflare': noCloudflare })
  await screen.findByText(/^Connect the VPS with your Cloudflare account first/)
  expect(screen.queryByLabelText('Domain')).toBeNull()
  expect(screen.queryByRole('button', { name: 'Add domain' })).toBeNull()
  location.hash = 'sites/docs/domains'
  click('Connect Cloudflare')
  expect(location.hash).toBe('#cloudflare')
  expect(placeBefore()).toBe('#sites/docs/domains')
})

test('a domain that leads to a deleted site can be removed', async () => {
  const sent = await open({ 'DELETE /sites/gone/domains/lost.example.com': refuse(502, 'Cloudflare did not answer') })
  fireEvent.click(within(screen.getByText(/^lost\.example\.com leads to/)).getByRole('button', { name: 'Remove this domain' }))
  expect(await alertText()).toBe('Cloudflare did not answer')
  expect(sent()).toEqual([{ method: 'DELETE', path: '/sites/gone/domains/lost.example.com', body: undefined }])
})

test('an older deployment goes live only after a confirmation', async () => {
  let isRefused = true
  const wait = held()
  location.hash = 'sites/docs'
  const sent = await openPage('deployments', { 'POST /sites/docs/live': () => isRefused ? refuse(409, 'A build is running')() : wait.answer() })
  await screen.findByRole('table', { name: 'Deployments' })
  click('Make live')
  expect(sent()).toEqual([])
  click('Make live', dialog('Go to deployment 1?'))
  expect(await alertText()).toBe('A build is running')
  isRefused = false
  click('Make live', dialog('Go to deployment 1?'))
  expect(button('Make live', dialog()).disabled).toBe(true)
  wait.release()
  await closed()
  const wanted = { method: 'POST', path: '/sites/docs/live', body: { deployment: 1 } }
  expect(sent()).toEqual([wanted, wanted])
})

test('deleting a site from its own page leads back to the list', async () => {
  location.hash = 'sites/docs'
  const sent = await openPage('settings', { 'DELETE /sites/docs': { ok: true } })
  click('Delete instance')
  type('Type "docs" to confirm', 'docs')
  click('Delete', dialog())
  await waitFor(() => expect(location.hash).toBe('#instances'))
  expect(sent()).toEqual([{ method: 'DELETE', path: '/sites/docs', body: { confirm: 'docs' } }])
})

test('a preview opens in a tab of its own, with an address that is asked for each time', async () => {
  const tab = { opener: window as unknown, close: vi.fn(), location: { replace: vi.fn() } }
  const opened = vi.spyOn(window, 'open').mockReturnValue(tab as unknown as Window)
  let passes = 0
  const sent = await openPage('overview', { 'POST /sites/docs/open': () => ({ url: `http://docs.vps.localhost:8790/open?pass=${++passes}` }) })
  for (const press of screen.getAllByRole('button', { name: 'Open preview' })) {
    press.click()
    await waitFor(() => expect(tab.location.replace).toHaveBeenCalledTimes(passes))
  }
  expect(tab.location.replace.mock.calls).toEqual([['http://docs.vps.localhost:8790/open?pass=1'], ['http://docs.vps.localhost:8790/open?pass=2']])
  expect(opened.mock.calls).toEqual([['', '_blank'], ['', '_blank']])
  expect(tab.opener).toBeNull()
  expect(sent()).toEqual(Array(2).fill({ method: 'POST', path: '/sites/docs/open', body: undefined }))
})

/** Where the browser is: at a computer with VPS Connect, or at a phone with the WireGuard app. */
const at = (address: string) => (window as unknown as { happyDOM: { setURL: (url: string) => void } }).happyDOM.setURL(address)

test('where a preview cannot open, its action says where it does', async () => {
  const before = location.href
  const opened = vi.spyOn(window, 'open')
  try {
    at('http://10.213.77.1/')
    const sent = await openPage('overview', { 'GET /domains': { ...web, domains: [] }, 'GET /sites': [{ ...docs, isPublic: false }, plain] })
    await screen.findByText('Private. Only you can see the site, on a computer with VPS Connect.')
    // Only the menu has it here, or nobody would find out where it works.
    click('Open preview')
    dialog('Open preview of docs').getByText(/^A preview opens only on a computer that is connected with VPS Connect\./)
    expect(opened).not.toHaveBeenCalled()
    expect(sent()).toEqual([])
  } finally { at(before) }
})

test('a site that is not live yet has no preview', async () => {
  await open()
  expect(row('plain').queryByRole('button', { name: 'Open preview' })).toBeNull()
  row('docs').getByRole('button', { name: 'Open preview' })
})
