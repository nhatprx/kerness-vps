import { fireEvent, screen, waitFor } from '@testing-library/react'
import { expect, test, vi } from 'vitest'
import { placeBefore } from '../src/app/routes.ts'
import { SitePage } from '../src/pages/SitePage.tsx'
import { SitesPage } from '../src/pages/SitesPage.tsx'
import type { DomainState, Site } from '../src/types.ts'
import { answers, noCloudflare, owner } from './samples.ts'
import { refuse, type Answers } from './server.ts'
import { alertText, button, click, dialog, held, row, start, type } from './submitting.tsx'

const [docs, plain] = answers['GET /sites'] as [Site, Site]
const web = answers['GET /domains'] as DomainState

async function open(more: Answers = {}) {
  const sent = start(<SitesPage me={owner} />, more)
  await screen.findByRole('table', { name: 'Sites' })
  // Domains come with a request of their own.
  await screen.findByRole('link', { name: 'docs.example.com' })
  return sent
}
const closed = () => waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())

test('a site is added with what people paste made clean', async () => {
  const wait = held()
  const sent = await open({ 'POST /sites': wait.answer })
  click('Add site')
  type('Name', 'blog')
  type('GitHub repository', ' https://github.com/someone/blog.git ')
  type('Branch', ' live ')
  type('Made with', 'eleventy')
  type('Output folder', './public/')
  click('Add variable')
  type('Name of the variable', ' VITE_A ')
  type('Value of VITE_A', 'one')
  click('Add', dialog())
  expect(button('Add', dialog()).disabled).toBe(true)
  click('Add', dialog())
  wait.release()
  await closed()
  expect(sent()).toEqual([{ method: 'POST', path: '/sites', body: {
    name: 'blog', repository: 'someone/blog', branch: 'live', private: false, command: 'npx @11ty/eleventy', output: 'public', singlePage: false, env: { VITE_A: 'one' },
  } }])
})

test('a bad name and two variables of one name do not leave the browser', async () => {
  const sent = await open()
  click('Add site')
  type('Name', 'My blog')
  type('GitHub repository', 'someone/blog')
  click('Add', dialog())
  expect(await alertText()).toMatch(/^The name must start/)
  type('Name', 'blog')
  click('Add variable')
  click('Add variable')
  const names = dialog().getAllByLabelText('Name of the variable')
  for (const name of names) fireEvent.change(name, { target: { value: 'A' } })
  click('Add', dialog())
  await screen.findByText('Two variables have the same name.')
  expect(sent()).toEqual([])
})

test('a site that the server refuses stays in the form', async () => {
  const sent = await open({ 'POST /sites': refuse(409, 'A site named blog already exists') })
  click('Add site')
  type('Name', 'blog')
  type('GitHub repository', 'git@github.com:someone/blog.git')
  click('Add', dialog())
  expect(await alertText()).toBe('A site named blog already exists')
  expect(dialog('Add site').getByLabelText<HTMLInputElement>('Name').value).toBe('blog')
  expect(button('Add', dialog()).disabled).toBe(false)
  expect(sent()).toMatchObject([{ body: { repository: 'someone/blog', command: 'npm run build', output: 'dist', singlePage: true } }])
})

test('a private site leads on to its deploy key, and the check deploys', async () => {
  const made: Site = { ...docs, name: 'secret', deployments: [], live: 0 }
  const list: Site[] = [docs, plain]
  let isAccepted = false
  const wait = held()
  const sent = await open({
    'GET /sites': () => list,
    'POST /sites': () => { list.push(made); return { ok: true } },
    'POST /sites/secret/deploy': () => isAccepted ? wait.answer() : refuse(400, 'GitHub refuses the key')(),
  })
  click('Add site')
  type('Name', 'secret')
  type('GitHub repository', 'someone/secret')
  type('Who can see the repository', 'private')
  click('Add', dialog())
  await screen.findByRole('dialog', { name: 'Deploy key of secret' })
  click('Check and deploy')
  expect(await alertText()).toBe('GitHub refuses the key')
  dialog('Deploy key of secret')
  isAccepted = true
  click('Check and deploy')
  expect(button('Check and deploy').disabled).toBe(true)
  wait.release()
  await closed()
  expect(sent().map(({ method, path }) => `${method} ${path}`)).toEqual(['POST /sites', 'POST /sites/secret/deploy', 'POST /sites/secret/deploy'])
  expect(sent()[0]!.body).toMatchObject({ private: true })
})

test('a stored variable stays unless it is replaced or removed', async () => {
  const sent = await open({ 'PUT /sites/docs': { ok: true } })
  click('Change', row('docs'))
  click('Save')
  await closed()
  click('Change', row('docs'))
  type('Value of VITE_API', 'new')
  type('Value of VITE_API', '')
  click('Save')
  await closed()
  click('Change', row('docs'))
  type('Value of VITE_API', 'new')
  click('Save')
  await closed()
  click('Change', row('docs'))
  click('Remove VITE_API')
  click('Save')
  await closed()
  expect(sent().map(({ body }) => (body as { env: object }).env)).toEqual([{ VITE_API: null }, { VITE_API: null }, { VITE_API: 'new' }, {}])
  expect(sent()[0]).toEqual({ method: 'PUT', path: '/sites/docs', body: {
    name: 'docs', repository: 'someone/docs', branch: 'main', private: true, command: 'npm run build', output: 'dist', singlePage: false, env: { VITE_API: null },
  } })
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
  const question = dialog('Delete static site docs?')
  click('Delete', question)
  type('Type "docs" to confirm', 'doc')
  click('Delete', question)
  expect(sent()).toEqual([])
  type('Type "docs" to confirm', 'docs')
  click('Delete', question)
  expect(await alertText()).toBe('It is building')
  dialog('Delete static site docs?')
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
  const sent = await open({ 'PUT /sites/docs/domains/www.example.com': wait.answer })
  click('Domains', row('docs'))
  type('Domain', 'http://WWW.example.com/')
  click('Save')
  expect(button('Save').disabled).toBe(true)
  expect(button('Remove', dialog()).disabled).toBe(true)
  wait.release()
  await screen.findByText('Creating www.example.com')
  // The window stays for the next one.
  expect(dialog('Domains of docs').getByLabelText<HTMLInputElement>('Domain').value).toBe('')
  expect(sent()).toEqual([{ method: 'PUT', path: '/sites/docs/domains/www.example.com', body: { takeOver: false } }])
})

test('a refused domain stays typed, and a domain is removed from its own site', async () => {
  const sent = await open({
    'PUT /sites/docs/domains/taken.example.com': refuse(409, 'That domain is in use'),
    'DELETE /sites/docs/domains/docs.example.com': { ok: true },
  })
  click('Domains', row('docs'))
  type('Domain', 'taken.example.com')
  click('Save')
  expect(await alertText()).toBe('That domain is in use')
  expect(dialog().getByLabelText<HTMLInputElement>('Domain').value).toBe('taken.example.com')
  click('Remove', dialog())
  await screen.findByText('docs.example.com is removed')
  expect(sent().at(-1)).toEqual({ method: 'DELETE', path: '/sites/docs/domains/docs.example.com', body: undefined })
})

test('the first domain needs Cloudflare, and the way there is offered instead of the form', async () => {
  start(<SitesPage me={owner} />, { 'GET /domains': { ...web, domains: [] }, 'GET /cloudflare': noCloudflare })
  await screen.findByRole('table', { name: 'Sites' })
  await waitFor(() => { click('Domains', row('docs')); dialog() })
  await screen.findByText(/^Connect the VPS with your Cloudflare account first/)
  expect(screen.queryByLabelText('Domain')).toBeNull()
  expect(screen.queryByRole('button', { name: 'Save' })).toBeNull()
  location.hash = 'sites'
  click('Connect Cloudflare', dialog())
  expect(location.hash).toBe('#cloudflare')
  expect(placeBefore()).toBe('#sites')
})

test('a domain that leads to a deleted site can be removed', async () => {
  const sent = await open({ 'DELETE /sites/gone/domains/lost.example.com': refuse(502, 'Cloudflare did not answer') })
  click('Remove this domain')
  expect(await alertText()).toBe('Cloudflare did not answer')
  expect(sent()).toEqual([{ method: 'DELETE', path: '/sites/gone/domains/lost.example.com', body: undefined }])
})

test('an older deployment goes live only after a confirmation', async () => {
  let isRefused = true
  const wait = held()
  location.hash = 'sites/docs'
  const sent = start(<SitePage name="docs" me={owner} />, { 'POST /sites/docs/live': () => isRefused ? refuse(409, 'A build is running')() : wait.answer() })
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
  const sent = start(<SitePage name="docs" me={owner} />, { 'DELETE /sites/docs': { ok: true } })
  await screen.findByRole('table', { name: 'Deployments' })
  click('Delete')
  type('Type "docs" to confirm', 'docs')
  click('Delete', dialog())
  await waitFor(() => expect(location.hash).toBe('#sites'))
  expect(sent()).toEqual([{ method: 'DELETE', path: '/sites/docs', body: { confirm: 'docs' } }])
})

test('a preview opens in a tab of its own, with an address that is asked for each time', async () => {
  const tab = { opener: window as unknown, close: vi.fn(), location: { replace: vi.fn() } }
  const opened = vi.spyOn(window, 'open').mockReturnValue(tab as unknown as Window)
  let passes = 0
  const sent = start(<SitePage name="docs" me={owner} />, { 'POST /sites/docs/open': () => ({ url: `http://docs.vps.localhost:8790/open?pass=${++passes}` }) })
  await screen.findByRole('table', { name: 'Deployments' })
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
    const sent = start(<SitePage name="docs" me={owner} />, { 'GET /domains': { ...web, domains: [] } })
    await screen.findByText('Private. Only you can see the site, on a computer with VPS Connect.')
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
