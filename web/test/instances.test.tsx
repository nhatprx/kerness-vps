import { cleanup, screen, waitFor, within } from '@testing-library/react'
import { expect, test } from 'vitest'
import { projectStateOf } from '../src/pages/InstanceParts.tsx'
import { InstancesPage } from '../src/pages/InstancesPage.tsx'
import { SitePage } from '../src/pages/SitePage.tsx'
import type { AppSummary, Me } from '../src/types.ts'
import { developer, developerSites, emptyAnswers, member, owner, ownProjects, projects, sites } from './samples.ts'
import { refuse, type Answers } from './server.ts'
import { button, click, row, start, type } from './submitting.tsx'

async function open(more: Answers = {}, me: Me = owner) {
  const sent = start(<InstancesPage me={me} />, more)
  await screen.findByRole('table', { name: 'Instances' })
  return sent
}
const names = () => screen.getAllByRole('row').slice(1).map(one => within(one).queryAllByRole('link')[0]?.textContent)

test('machines, apps, static sites and functions are in one list, each with what it is and how it is', async () => {
  await open()
  await screen.findByText('hello')
  expect(names()).toEqual(['blog', 'docs', 'hello', 'mailer', 'new', 'plain', 'resize', 'shop'])
  row('hello').getByText('Function · Node.js')
  row('hello').getByText('At most 128 MB')
  row('mailer').getByText('Function · of dana · Python · someone/mailer, main')
  expect(row('hello').getAllByRole('link').map(link => link.getAttribute('href'))).toEqual(['#functions/hello', '#functions/hello/stats', 'https://hello.example.com'])
  row('shop').getByText('App · Ubuntu 26.04, uses Agent Pool')
  row('blog').getByText('Machine · Ubuntu 26.04')
  row('docs').getByText('Static site · someone/docs, main')
  expect(row('docs').getAllByRole('link')[0]!.getAttribute('href')).toBe('#sites/docs')
  expect(row('shop').getAllByRole('link')[0]!.getAttribute('href')).toBe('#projects/shop')
  // The app failed to deploy, and the version before it has trouble. What is off has no health.
  await row('shop').findByText('Trouble')
  expect(row('shop').getByRole('link', { name: /^Trouble, RAM full .*Statistics of shop$/ }).getAttribute('href')).toBe('#projects/shop/stats')
  row('shop').getByText('Last deployment failed')
  row('shop').getByText('10%')
  row('shop').getByText('70')
  row('shop').getByText('12 failed')
  row('docs').getByText('40 requests')
  expect(row('blog').queryByText(/^(Healthy|Trouble|No answer)$/)).toBeNull()
  row('shop').getByText('1 / 2 GB')
  row('docs').getByText('Shared')
})

test('the list is sorted by health, with the worst first, and by what is used most', async () => {
  await open()
  await row('shop').findByText('Trouble')
  const press = (name: string) => click(name, within(screen.getAllByRole('row')[0]!))
  press('Health')
  expect(names().slice(0, 3)).toEqual(['shop', 'docs', 'hello'])
  press('Visitors, 24 h')
  expect(names().slice(0, 4)).toEqual(['shop', 'docs', 'hello', 'blog'])
  press('CPU')
  expect(names()[0]).toBe('shop')
  press('CPU') // what is not known stays last
  expect(names()[0]).toBe('shop')
})

test('whose an instance is stands next to its kind, once there are others', async () => {
  await open({ 'GET /projects': { ...projects, projects: projects.projects.map(one => (one.name === 'blog' ? { ...one, owner: 'dana' } : one)) } })
  row('blog').getByText('Machine · of dana · Ubuntu 26.04')
  row('shop').getByText('App · Ubuntu 26.04, uses Agent Pool')
})

test('the list is searched by all that it says, and filtered', async () => {
  await open({ 'GET /projects': { ...projects, projects: projects.projects.map(one => (one.name === 'blog' ? { ...one, owner: 'dana' } : one)) } })
  await row('docs').findByRole('link', { name: 'docs.example.com' })
  type('Search', 'SITE someone/pl')
  expect(names()).toEqual(['plain'])
  type('Search', 'shop.example')
  expect(names()).toEqual(['shop'])
  type('Search', 'nothing like it')
  screen.getByText('No instance fits.')
  click('Show all')
  expect(names()).toHaveLength(8)
  type('Kind', 'Machine')
  expect(names()).toEqual(['blog', 'new'])
  type('State', 'stopped')
  expect(names()).toEqual(['blog'])
  type('State', '')
  type('Kind', 'Function')
  expect(names()).toEqual(['hello', 'mailer', 'resize'])
  type('Kind', '')
  type('State', 'attention')
  expect(names()).toEqual(['docs', 'mailer', 'plain', 'shop'])
  type('State', '')
  type('Person', 'dana')
  expect(names()).toEqual(['blog', 'mailer'])
})

test('a machine and a static site can have the same name', async () => {
  await open({ 'GET /sites': [{ ...sites[0]!, name: 'shop', deployments: [] }], 'GET /functions': refuse(500, 'No functions') })
  await screen.findByText('Functions: No functions')
  expect(names()).toEqual(['blog', 'new', 'shop', 'shop'])
  button('Actions for shop')
  button('Actions for the site shop')
})

test('nothing yet offers the first one, and a member hears whom to ask', async () => {
  await open(emptyAnswers)
  screen.getByText('No instances yet')
  expect(screen.queryByLabelText('Search')).toBeNull()
  click('New instance')
  expect(location.hash).toBe('#instances/new')
  cleanup()
  await open({ ...emptyAnswers }, member)
  screen.getByText(/^No instance is shared with you yet/)
  expect(screen.queryByRole('button', { name: 'New instance' })).toBeNull()
})

test('the list works without the health and the domains, and says when it is old', async () => {
  await open({ 'GET /health': refuse(500, 'No statistics'), 'GET /domains': refuse(500, 'Broken') })
  await screen.findByText('Domains: Broken')
  expect(names()).toHaveLength(8)
  // Nobody knows whether they are private. A function says it itself.
  expect(screen.queryAllByText('Private')).toHaveLength(2)
  cleanup()
  start(<InstancesPage me={owner} />, { 'GET /sites': refuse(500, 'No sites') })
  await screen.findByText('No sites')
})

test('static sites and functions stay in the list when Incus does not answer, and nothing is said about the others', async () => {
  start(<InstancesPage me={owner} />, { 'GET /projects': refuse(502, 'Incus does not answer') })
  await screen.findByText('Incus does not answer')
  expect(names()).toEqual(['docs', 'hello', 'mailer', 'plain', 'resize'])
  expect(screen.queryByText(/which does not exist any more/)).toBeNull()
  expect(screen.queryByRole('button', { name: 'New instance' })).toBeNull()
  cleanup()
  start(<InstancesPage me={owner} />, { ...emptyAnswers, 'GET /projects': refuse(502, 'Incus does not answer') })
  await screen.findByText('The other instances cannot be shown now.')
  expect(screen.queryByText('No instances yet')).toBeNull()
})

test('a developer sees what they may use, and that others are of the VPS', async () => {
  await open({ 'GET /projects': ownProjects, 'GET /sites': developerSites() }, developer)
  const allowance = within(screen.getByLabelText('What you may use'))
  allowance.getByText('2 / 3')
  expect(screen.queryByLabelText('What the instances use of the VPS')).toBeNull()
  expect(screen.queryByLabelText('Person')).toBeNull()
})

test('the state says what happens with the app, after what happens with its machine', () => {
  const app: AppSummary = { state: 'ready', isLive: true, isDraft: false, port: 80, error: '' }
  const of = (more: Partial<AppSummary> | null, rest = {}) => projectStateOf({ busy: null, state: 'running', app: more && { ...app, ...more }, ...rest }).text
  expect([of({}), of(null), of({}, { state: 'stopped' }), of({}, { busy: 'Restarting' })]).toEqual(['Running', 'Running', 'Stopped', 'Restarting…'])
  expect([of({ isDraft: true }), of({ state: 'building' }), of({ state: 'building', isLive: false }), of({ state: 'starting' })]).toEqual(['Setup not finished', 'Building a new version…', 'Building…', 'Starting…'])
  expect([of({ state: 'failed' }), of({ state: 'failed', isLive: false }), of({ state: '', isLive: false }), of({ state: '', isLive: false, error: 'No key' })])
    .toEqual(['Last deployment failed', 'Deployment failed', 'Not deployed yet', 'No access to the code'])
})

test('the page of a static site has the tabs that fit it, and never a terminal', async () => {
  const tabs = () => within(screen.getByRole('navigation', { name: 'Parts of docs' })).getAllByRole('link').map(({ textContent }) => textContent)
  start(<SitePage name="docs" tab="terminal" me={owner} />)
  await screen.findByRole('navigation')
  expect(tabs()).toEqual(['Overview', 'Deployments', 'Variables', 'Domains', 'Statistics', 'Settings'])
  screen.getByRole('region', { name: 'Overview' })
  cleanup()
  start(<SitePage name="docs" tab="settings" me={developer} />, { 'GET /sites': [{ ...sites[0]!, owner: '', canManage: false, repository: '', env: [] }] })
  await screen.findByRole('navigation')
  expect(tabs()).toEqual(['Overview', 'Deployments', 'Statistics'])
  expect(screen.queryByRole('button', { name: 'Open its log' })).toBeNull()
})

test('a static site that is built is published with one click, and only then', async () => {
  const [docs, plain] = sites
  const quiet = { 'GET /domains': { domains: [], connected: true, error: null } }
  const sent = start(<SitePage name="docs" tab="overview" me={owner} />, { ...quiet, 'GET /sites': [{ ...docs!, isPublic: false }], 'PUT /sites/docs/public': { address: 'docs.example.com' } })
  click('Publish', within(await screen.findByRole('region', { name: 'Publish' })))
  await waitFor(() => expect(sent()).toEqual([{ method: 'PUT', path: '/sites/docs/public', body: undefined }]))
  cleanup()
  start(<SitePage name="plain" tab="overview" me={owner} />, { ...quiet, 'GET /sites': [plain!] })
  await screen.findByRole('navigation')
  expect(screen.queryByRole('region', { name: 'Publish' })).toBeNull()
})
