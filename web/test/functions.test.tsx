import { cleanup, render, screen, waitFor, within } from '@testing-library/react'
import { expect, test } from 'vitest'
import { codeOf, RUNTIMES, sourceOf } from '../src/pages/FunctionForms.tsx'
import { FunctionPage } from '../src/pages/FunctionPage.tsx'
import { functionStateOf } from '../src/pages/FunctionParts.tsx'
import { InstancesPage } from '../src/pages/InstancesPage.tsx'
import { NewInstancePage } from '../src/pages/NewInstancePage.tsx'
import { PeoplePage } from '../src/pages/PeoplePage.tsx'
import type { FunctionInstance, Me } from '../src/types.ts'
import { ToastProvider } from '../src/ui/toast.tsx'
import { answers, developer, developerFunctions, developerSites, functionList, functions, member, owner, ownProjects } from './samples.ts'
import { refuse, serve, type Answers } from './server.ts'
import { alertText, button, click, dialog, held, row, start, type } from './submitting.tsx'

const [hello, mailer, resize] = functions as [FunctionInstance, FunctionInstance, FunctionInstance]
const field = (label: string) => screen.getByLabelText<HTMLInputElement>(label, { selector: 'input, select, textarea' })

async function page(name: string, tab = 'overview', more: Answers = {}) {
  const sent = start(<FunctionPage name={name} tab={tab} me={owner} />, more)
  await screen.findByRole('navigation')
  return sent
}
async function make(more: Answers = {}, me: Me = owner) {
  const sent = start(<NewInstancePage me={me} />, more)
  const choice = await screen.findByLabelText<HTMLInputElement>('Function')
  // The list of functions comes by itself.
  await waitFor(() => expect(screen.queryByText('Loading…')).toBeNull())
  return { sent, choice }
}
const firstLimits = { memoryMB: 128, timeout: 30, concurrency: 10 }

test('a function works with nothing but a name, and opens with its log', async () => {
  const { sent, choice } = await make({ 'POST /functions': { ok: true } })
  choice.click()
  expect((await screen.findByLabelText<HTMLTextAreaElement>('Code', { selector: 'textarea' })).value).toBe(RUNTIMES.node.sample)
  type('Name', 'greet')
  click('Deploy')
  await waitFor(() => expect(location.hash).toBe('#functions/greet/deployments'))
  expect(sent()).toEqual([{ method: 'POST', path: '/functions', body: { name: 'greet', config: { runtime: 'node', entry: 'index.mjs', code: RUNTIMES.node.sample, ...firstLimits, schedules: [] }, env: {} } }])
})

test('the sample follows the language, but never in place of what somebody typed', async () => {
  const { choice } = await make()
  choice.click()
  await screen.findByLabelText('Language')
  type('Language', 'python')
  expect(field('Code').value).toBe(RUNTIMES.python.sample)
  type('Code', 'mine')
  type('Language', 'node')
  expect(field('Code').value).toBe('mine')
})

test('a function from a repository, with schedules, variables and limits', async () => {
  const { sent, choice } = await make({ 'POST /functions': { ok: true } })
  choice.click()
  await screen.findByLabelText('Language')
  type('Language', 'python')
  type('Where the code is', 'github')
  type('GitHub repository', 'https://github.com/someone/My_Bot')
  expect(field('Name').value).toBe('my-bot')
  expect(field('File').value).toBe('main.py')
  type('Folder', './jobs/')
  click('Add schedule')
  type('When', '0 8 * * 1-5')
  screen.getByText('At 08:00, Monday to Friday')
  type('Time zone', 'Europe/Berlin')
  type('Path', 'morning')
  click('Add variable')
  type('Name of the variable', 'TOKEN')
  type('Value of TOKEN', 'abc')
  type('RAM, MB', '256')
  click('Deploy')
  await waitFor(() => expect(location.hash).toBe('#functions/my-bot/deployments'))
  expect(sent().map(({ method, path, body }) => [`${method} ${path}`, body])).toEqual([
    ['POST /functions', { name: 'my-bot', config: {
      runtime: 'python', entry: 'main.py', repository: 'someone/My_Bot', branch: 'main', folder: 'jobs', private: false, ...firstLimits, memoryMB: 256, schedules: [{ cron: '0 8 * * 1-5', zone: 'Europe/Berlin', path: '/morning' }],
    }, env: { TOKEN: 'abc' } }],
  ])
})

test('what is not right stays in the form and is said at its place', async () => {
  let answer: () => unknown = refuse(409, 'The name greet is taken')
  const { sent, choice } = await make({ 'POST /functions': () => answer() })
  choice.click()
  await screen.findByLabelText('Language')
  // A name is free only when no instance of any kind has it.
  for (const name of ['shop', 'docs', 'hello']) {
    await screen.findByLabelText('Name')
    type('Name', name)
    await waitFor(() => { click('Deploy'); expect(screen.getByRole('alert').textContent).toMatch(new RegExp(`^The name ${name} is taken\\. ${name}-2 is free`)) })
  }
  type('Name', 'greet')
  click('Add schedule')
  type('Cron line', '0 25 * * *')
  expect(await alertText()).toBe('"25" is no hour')
  click('Deploy')
  await screen.findByText('One of the schedules is not right yet.')
  type('Cron line', '0 5 * * *')
  type('Time zone', 'Mars/Base')
  await screen.findByText(/^No time zone has this name/)
  click('Remove schedule 1')
  expect(sent()).toEqual([])
  click('Deploy')
  await screen.findByText('The name greet is taken')
  answer = refuse(500, 'The disk is full')
  type('Name', 'greet-2')
  click('Deploy')
  await screen.findByText('The disk is full')
  expect(field('Name').value).toBe('greet-2')
})

test('variables that are refused stay in the form, and say so there', async () => {
  const { sent, choice } = await make({ 'POST /functions': refuse(400, 'Variables that begin with KERNESS_ or LISTEN_ belong to the VPS') })
  choice.click()
  await screen.findByLabelText('Language')
  type('Name', 'greet')
  click('Add variable')
  type('Name of the variable', 'KERNESS_KEY')
  click('Deploy')
  await screen.findByText('Variables that begin with KERNESS_ or LISTEN_ belong to the VPS')
  expect(field('Name of the variable').value).toBe('KERNESS_KEY')
  expect(sent()).toHaveLength(1)
})

test('a private repository gets its deploy key after the function is there', async () => {
  let list = functionList
  const secret = { ...mailer, name: 'secret', key: 'ssh-ed25519 AAAA secret', config: { ...mailer.config, repository: 'someone/secret' } }
  const { sent, choice } = await make({ 'GET /functions': () => list, 'POST /functions': () => { list = { ...functionList, functions: [...functions, secret] }; return { ok: true } }, 'POST /functions/secret/deploy': { ok: true } })
  choice.click()
  await screen.findByLabelText('Language')
  type('Where the code is', 'github')
  type('GitHub repository', 'someone/secret')
  type('Who can see the repository', 'private')
  click('Deploy')
  await screen.findByRole('dialog', { name: 'Deploy key of secret' })
  click('Check and deploy')
  await waitFor(() => expect(location.hash).toBe('#functions/secret/deployments'))
  expect(sent().map(({ path }) => path)).toEqual(['/functions', '/functions/secret/deploy'])
})

test('who may make a function: as many as the owner allows', async () => {
  const their = { 'GET /projects': ownProjects, 'GET /sites': developerSites() }
  const limits = developerFunctions.limits!
  const none = await make({ ...their, 'GET /functions': { functions: [], limits: { ...limits, count: 0 }, used: { count: 0 } } }, member)
  await screen.findByText('Only for people who got room for functions from the owner of the VPS.')
  expect(none.choice.disabled).toBe(true)
  cleanup()
  const full = await make({ ...their, 'GET /functions': { ...developerFunctions, used: { count: 10 } } }, developer)
  await screen.findByText(/^You have as many functions as you may/)
  expect(full.choice.disabled).toBe(true)
  cleanup()
  // Somebody with room for functions only.
  start(<InstancesPage me={member} />, { 'GET /projects': { ...ownProjects, projects: [] }, 'GET /sites': [], 'GET /functions': developerFunctions })
  await screen.findByText(/^1 of your 10 functions are in use/)
  expect(button('New instance').disabled).toBe(false)
  expect(screen.queryByText(/no room for another instance/)).toBeNull()
})

test('the page of a function says where it is, what it does and how its runs went', async () => {
  await page('hello')
  expect(within(screen.getByRole('navigation')).getAllByRole('link').map(({ textContent }) => textContent)).toEqual(['Overview', 'Deployments', 'Code', 'Schedules', 'Variables', 'Output', 'Domains', 'Statistics', 'Settings'])
  const overview = within(screen.getByRole('region', { name: 'Overview' }))
  expect(overview.getByRole('link', { name: 'hello.example.com' }).getAttribute('href')).toBe('https://hello.example.com')
  overview.getByText('At 03:00, every day (Europe/Berlin)')
  overview.getByText('128 MB of RAM, 30 s for each run, 10 at the same time')
  expect(screen.queryByRole('region', { name: 'Publish' })).toBeNull()
  const runs = within(screen.getByRole('table', { name: 'Recent runs' }))
  runs.getByText('No answer')
  runs.getByText('The function took too long, and was ended')
  cleanup()
  start(<FunctionPage name="gone" tab="overview" me={owner} />)
  await screen.findByText(/^There is no instance named gone/)
})

test('a function is tried, and published when it is right', async () => {
  let list = { ...functionList, functions: [{ ...hello, isPublic: false }] }
  const answer = held({ status: 201, body: '{"ok":true}', ms: 31 })
  const sent = await page('hello', 'overview', { 'GET /functions': () => list, 'POST /functions/hello/try': answer.answer, 'POST /functions/hello/publish': () => { list = functionList; return { ok: true } } })
  type('Method', 'POST')
  type('Path', 'orders?id=1')
  type('Body', '{"a":1}')
  click('Call it')
  expect((await screen.findByRole<HTMLButtonElement>('button', { name: 'Calling…' })).disabled).toBe(true)
  answer.release()
  await screen.findByText('{"ok":true}')
  within(screen.getByRole('status', { name: 'Answer' })).getByText('201')
  click('Publish', within(screen.getByRole('region', { name: 'Publish' })))
  await screen.findByText('Creating hello.example.com')
  await waitFor(() => expect(screen.queryByRole('region', { name: 'Publish' })).toBeNull())
  expect(sent()).toEqual([
    { method: 'POST', path: '/functions/hello/try', body: { method: 'POST', path: '/orders?id=1', body: '{"a":1}' } },
    { method: 'POST', path: '/functions/hello/publish', body: undefined },
  ])
})

test('without a main domain nothing offers to publish, and nothing is tried before the first deployment', async () => {
  await page('resize')
  expect(button('Call it').disabled).toBe(true)
  expect(screen.queryByText('Publish')).toBeNull()
})

test('the code is changed with all else as it was', async () => {
  const sent = start(<FunctionPage name="hello" tab="code" me={owner} />, { 'PUT /functions/hello': { ok: true } })
  await screen.findByRole('navigation')
  expect(button('Save and deploy').disabled).toBe(true)
  type('Code', '  ')
  click('Save and deploy')
  await screen.findByText('Type some code first.')
  type('Code', 'x'.repeat(256 * 1024 + 1))
  await screen.findByText(/^This is more than 256 KB/)
  type('Code', 'export default () => 1')
  click('Save and deploy')
  await waitFor(() => expect(sent()).toEqual([{ method: 'PUT', path: '/functions/hello', body: { config: { ...hello.config, code: 'export default () => 1' } } }]))
  await waitFor(() => expect(button('Save and deploy').disabled).toBe(true))
})

test('what is typed stays there while somebody looks at another tab', async () => {
  serve(answers)
  const at = (tab: string) => <ToastProvider><FunctionPage name="hello" tab={tab} me={owner} /></ToastProvider>
  const { rerender } = render(at('code'))
  await screen.findByRole('navigation')
  type('Code', 'half a thought')
  rerender(at('output'))
  await screen.findByText(/The last line/)
  rerender(at('code'))
  expect(field('Code').value).toBe('half a thought')
})

test('going from a repository to typed code leaves nothing of the repository', () => {
  const typed = JSON.parse(JSON.stringify({ ...mailer.config, ...sourceOf({ ...codeOf(mailer.config), isTyped: true, code: 'mine' }) })) as object
  expect(typed).toEqual({ runtime: 'python', code: 'mine', entry: 'main.py', memoryMB: 256, timeout: 60, concurrency: 5, schedules: [] })
})

test('schedules, limits and variables are saved each by itself', async () => {
  const sent = await page('hello', 'schedules', { 'PUT /functions/hello': { ok: true } })
  type('Cron line', '*/10  * * * *')
  screen.getByText('Every 10 minutes')
  click('Save and deploy')
  await waitFor(() => expect(sent()[0]?.body).toEqual({ config: { ...hello.config, schedules: [{ cron: '*/10 * * * *', zone: 'Europe/Berlin', path: '/clean' }] } }))
  cleanup()
  const limits = await page('hello', 'settings', { 'PUT /functions/hello': { ok: true } })
  type('Longest run, seconds', '60')
  click('Save and deploy')
  await waitFor(() => expect(limits()[0]?.body).toEqual({ config: { ...hello.config, timeout: 60 } }))
  cleanup()
  const env = await page('hello', 'variables', { 'PUT /functions/hello/env': { ok: true } })
  await screen.findByLabelText('Value of API_KEY')
  type('Value of API_KEY', 'new')
  click('Save')
  await waitFor(() => expect(env()[0]?.body).toEqual({ env: { API_KEY: 'new' } }))
})

test('a failed deployment says why, and an older one can answer again', async () => {
  await page('mailer', 'deployments')
  screen.getByText(/^Deployment 2 failed: No module named requests\. Callers still get the answers of deployment 1\./)
  click('Open its log')
  await dialog('Log of deployment 2').findByText(/The last line/)
  cleanup()
  const sent = await page('hello', 'deployments', { 'POST /functions/hello/back': { ok: true } })
  click('Make live', row('Deployment 1'))
  click('Make live', dialog('Go to deployment 1?'))
  await waitFor(() => expect(sent()).toEqual([{ method: 'POST', path: '/functions/hello/back', body: { number: 1 } }]))
  cleanup()
  await page('resize', 'deployments')
  await within(screen.getByRole('region', { name: 'Log of deployment 1' })).findByText(/The last line/)
})

test('output, statistics, and deleting with the name typed', async () => {
  await page('hello', 'output')
  await screen.findByText(/The last line/)
  cleanup()
  await page('hello', 'stats')
  await screen.findByRole('region', { name: 'Requests' })
  expect(screen.queryByRole('region', { name: 'RAM' })).toBeNull()
  cleanup()
  const sent = await page('hello', 'settings', { 'DELETE /functions/hello': { ok: true } })
  click('Delete instance')
  const ask = dialog('Delete instance hello?')
  expect(button('Delete', ask).disabled).toBe(true)
  type('Type "hello" to confirm', 'hello')
  click('Delete', ask)
  await waitFor(() => expect(location.hash).toBe('#instances'))
  expect(sent()).toEqual([{ method: 'DELETE', path: '/functions/hello', body: { confirm: 'hello' } }])
})

test('the state of a function', () => {
  const of = (more: Partial<FunctionInstance>) => functionStateOf({ ...resize, ...more }).text
  expect([of({}), of({ live: 1 }), of({ state: 'failed' }), of({ state: 'failed', live: 1 }), of({ state: 'ready', live: 1 }), of({ state: 'none' })])
    .toEqual(['Deploying…', 'Deploying a new version…', 'Deployment failed', 'Last deployment failed', 'Ready', 'Not deployed yet'])
})

test('the owner says how many functions somebody may have', async () => {
  const sent = start(<PeoplePage />, { 'PUT /people/p4/limits': { ok: true }, 'PUT /people/p4/function-limits': { ok: true } })
  await screen.findByRole('table', { name: 'People' })
  row('dana').getByText('At most 10')
  click('Limits', row('dana'))
  type('Functions', '20')
  type('Their disk, GB', '8')
  click('Save')
  await waitFor(() => expect(sent().map(({ path, body }) => [path, body])).toEqual([
    ['/people/p4/limits', { projects: 3, cpu: 4, memoryGB: 4, diskGB: 60 }], ['/people/p4/function-limits', { count: 20, cpu: 1, memoryGB: 1, diskGB: 8 }],
  ]))
})

test('a version whose code is gone cannot answer again, and an unreadable repository is said', async () => {
  await page('hello', 'deployments', { 'GET /functions': { ...functionList, functions: [{ ...hello, error: 'GitHub refuses the deploy key', deployments: hello.deployments.map(one => ({ ...one, isKept: false })) }] } })
  screen.getByText('Cannot look for new commits: GitHub refuses the deploy key')
  expect(row('Deployment 1').queryByRole('button', { name: 'Make live' })).toBeNull()
})

test('the owner gives a function a name of their own, and nobody else does', async () => {
  const web = { domains: [{ name: 'hooks.example.com', function: 'hello' }, { name: 'lost.example.com', function: 'gone' }], connected: true, error: null }
  const sent = await page('hello', 'domains', { 'GET /domains': web, 'PUT /functions/hello/domains/api.example.com': { ok: true } })
  await screen.findByRole('link', { name: 'hooks.example.com' })
  type('Domain', 'api.example.com')
  click('Add domain')
  await waitFor(() => expect(sent().map(({ method, path }) => `${method} ${path}`)).toEqual(['PUT /functions/hello/domains/api.example.com']))
  cleanup()
  // It is public with such a name too, so nothing says that it is private.
  await page('hello', 'overview', { 'GET /domains': web, 'GET /functions': { ...functionList, functions: [{ ...hello, isPublic: false }] } })
  await screen.findByRole('link', { name: 'hooks.example.com' })
  expect(screen.queryByText(/^Private/)).toBeNull()
  cleanup()
  start(<FunctionPage name="mailer" tab="overview" me={developer} />, { 'GET /functions': developerFunctions })
  await screen.findByRole('navigation')
  expect(screen.queryByRole('link', { name: 'Domains' })).toBeNull()
  cleanup()
  const lost = start(<InstancesPage me={owner} />, { 'GET /domains': web, 'DELETE /functions/gone/domains/lost.example.com': { ok: true } })
  await screen.findByText(/^lost\.example\.com leads to the instance gone/)
  click('Remove this domain')
  await waitFor(() => expect(lost()).toHaveLength(1))
})

test('removing somebody says what happens with their functions', async () => {
  start(<PeoplePage />)
  await screen.findByRole('table', { name: 'People' })
  click('Remove', row('dana'))
  await screen.findByRole('dialog', { name: 'Remove dana?' })
  dialog('Remove dana?').getByText(/Their functions \(mailer\) stay as they are, with their addresses and schedules, and are yours from then on\./)
})
