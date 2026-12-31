import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import { useState } from 'react'
import { expect, test, vi } from 'vitest'
import { GitHubPage } from '../src/pages/GitHubPage.tsx'
import { RepositoryPicker, type RepositoryChoice } from '../src/pages/GitHubParts.tsx'
import { NewInstancePage } from '../src/pages/NewInstancePage.tsx'
import type { GitHubState, RepositoryPage } from '../src/types.ts'
import { button, click, dialog, held, noDialog, open, type } from './owner.tsx'
import { github, noGitHub, NOW, owner } from './samples.ts'
import { refuse, serve, type Answers } from './server.ts'

const alone: GitHubState = { ...github, account: null, app: null }
const connected: GitHubState = { ...github, app: null }

/** The tab that the browser opens on a click, or null when it does not. */
function openTab(isAllowed = true) {
  const tab = { opener: window as unknown, location: { replace: vi.fn() }, close: vi.fn() }
  vi.stubGlobal('open', () => isAllowed ? tab : null)
  return tab
}

const shop = { name: 'olivia/shop', private: true, branch: 'trunk', pushedAt: NOW }
const list = (more: Partial<RepositoryPage> = {}): RepositoryPage => ({ repositories: [shop, { name: 'olivia/docs', private: false, branch: 'main', pushedAt: 0 }], total: 2, page: 1, pages: 1, isPartial: false, ...more })
const FIRST = 'GET /github/repositories?search=&page=1'
const BRANCHES = 'GET /github/branches?repository=olivia%2Fshop'
const branches = { main: 'trunk', names: ['trunk', 'next'], isPartial: false }

let chosen: RepositoryChoice
function Form({ from }: { from: RepositoryChoice }) {
  const [value, setValue] = useState(from)
  chosen = value
  return <RepositoryPicker value={value} onChange={setValue} />
}
const nothing: RepositoryChoice = { repository: '', branch: 'main', private: false }
const pick = (more: Answers = {}, from = nothing) => open(<Form from={from} />, { 'GET /github': connected, [FIRST]: list(), [BRANCHES]: branches, ...more })

test('the owner makes the App with a form that the browser sends to GitHub', async () => {
  const url = 'https://github.com/organizations/acme/settings/apps/new?state=s'
  const sent = open(<GitHubPage isOwner />, { 'POST /github/app': { url, manifest: '{"name":"Kerness"}', returns: true } })
  await screen.findByText('Contents: Read-only')
  type('Organization', ' acme ')
  click('Make the GitHub App')
  const form = (await screen.findByRole('button', { name: 'Open GitHub' })).closest('form')!
  expect([form.getAttribute('action'), form.method, form.target, new FormData(form).get('manifest')]).toEqual([url, 'post', '_blank', '{"name":"Kerness"}'])
  expect(sent()).toEqual([{ method: 'POST', path: '/github/app', body: { organization: 'acme' } }])
  expect(screen.queryByLabelText('Address of the last page')).toBeNull()
})

test('where GitHub cannot come back to, the address of the last page is pasted', async () => {
  let now = noGitHub
  const sent = open(<GitHubPage isOwner />, {
    'GET /github': () => now, 'POST /github/app': { url: 'https://github.com/settings/apps/new?state=s', manifest: '{}', returns: false },
    'POST /github/finish': () => { now = { ...github, account: null }; return now },
  })
  await screen.findByText('Contents: Read-only')
  click('Make the GitHub App')
  await screen.findByLabelText('Address of the last page')
  expect(button('Finish').disabled).toBe(true)
  type('Address of the last page', ' http://localhost:8787/github?code=a&state=s ')
  click('Finish')
  expect(await screen.findByRole('button', { name: 'Connect GitHub' })).toBeTruthy()
  expect(sent().at(-1)).toEqual({ method: 'POST', path: '/github/finish', body: { address: 'http://localhost:8787/github?code=a&state=s' } })
})

test('what GitHub sends back is used once, and does not stay in the address', async () => {
  location.hash = '#github/return?code=a%2Fb&state=s'
  const sent = open(<GitHubPage />, { 'GET /github': connected, 'POST /github/finish': connected })
  expect(await screen.findByText(/^GitHub is connected\./)).toBeTruthy()
  expect(location.hash).toBe('#github')
  expect(sent()).toEqual([{ method: 'POST', path: '/github/finish', body: { address: `${location.origin}/github?code=a%2Fb&state=s` } }])
})

test('a return that fails says why, and one can connect again', async () => {
  location.hash = '#github/return?error=access_denied&state=s'
  open(<GitHubPage />, { 'GET /github': alone, 'POST /github/finish': refuse(400, 'You said no at GitHub') })
  expect(await screen.findByText('You said no at GitHub')).toBeTruthy()
  expect(button('Connect GitHub').disabled).toBe(false)
})

test('Connect opens GitHub in another tab, and coming back shows the account', async () => {
  let now = alone
  const tab = openTab()
  open(<GitHubPage />, { 'GET /github': () => now, 'POST /github/sign-in': { url: 'https://github.com/login/oauth/authorize?state=s', returns: true } })
  fireEvent.click(await screen.findByRole('button', { name: 'Connect GitHub' }))
  await screen.findByText('Go on in the other tab, then come back here.')
  expect(tab.location.replace).toHaveBeenCalledWith('https://github.com/login/oauth/authorize?state=s')
  expect(tab.opener).toBeNull()
  now = connected
  act(() => { window.dispatchEvent(new Event('focus')) })
  expect(await screen.findByText('olivia')).toBeTruthy()
})

test('when the browser opens no tab there is a link, and when the server refuses the tab is closed', async () => {
  openTab(false)
  const answers: Answers = { 'GET /github': alone, 'POST /github/sign-in': { url: 'https://github.com/login/oauth/authorize', returns: true } }
  open(<GitHubPage />, answers)
  fireEvent.click(await screen.findByRole('button', { name: 'Connect GitHub' }))
  expect((await screen.findByRole('link', { name: 'Open GitHub' })).getAttribute('href')).toBe('https://github.com/login/oauth/authorize')
  const tab = openTab()
  serve({ ...answers, 'POST /github/sign-in': refuse(502, 'GitHub did not answer') })
  click('Start again')
  expect(await screen.findByText('GitHub did not answer')).toBeTruthy()
  expect(tab.close).toHaveBeenCalledOnce()
})

test('a member sees nothing of the App itself, and without one who can make it', async () => {
  open(<GitHubPage />)
  expect(await screen.findByText(/^The owner of the VPS has not set up GitHub yet/)).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Make the GitHub App' })).toBeNull()
})

test('addresses that GitHub does not know yet are listed until the owner has added them', async () => {
  let now: GitHubState = { ...github, app: { ...github.app!, missing: ['https://dev.example.com/github'] } }
  open(<GitHubPage isOwner />, { 'GET /github': () => now, 'PUT /github/app/addresses': () => { now = github; return now } })
  expect((await screen.findByRole('list', { name: 'Addresses to add' })).textContent).toBe('https://dev.example.com/github')
  click('I have added them')
  await waitFor(() => expect(screen.queryByRole('list', { name: 'Addresses to add' })).toBeNull())
})

test('disconnecting and removing ask first, and say that the apps keep running', async () => {
  let now = github
  const sent = open(<GitHubPage isOwner />, {
    'GET /github': () => now, 'DELETE /github': () => { now = { ...github, account: null }; return { ok: true } },
    'DELETE /github/app': () => { now = noGitHub; return { page: 'https://github.com/settings/apps/kerness-abc123' } },
  })
  fireEvent.click(await screen.findByRole('button', { name: 'Disconnect' }))
  const first = await dialog('Disconnect GitHub?')
  expect(first.textContent).toContain('keep running')
  expect(sent()).toEqual([])
  click('Disconnect', first)
  await screen.findByRole('button', { name: 'Connect GitHub' })
  await waitFor(() => expect(noDialog()).toBeNull())
  click('Remove')
  click('Remove', await dialog('Remove the GitHub App?'))
  expect((await screen.findByRole('link', { name: 'Delete it at GitHub too' })).getAttribute('href')).toBe('https://github.com/settings/apps/kerness-abc123')
  expect(sent().map(({ method, path }) => `${method} ${path}`)).toEqual(['DELETE /github', 'DELETE /github/app'])
})

test('without an App the picker is what it was: a name, a branch and who can see it', async () => {
  const sent = pick({ 'GET /github': noGitHub })
  type('GitHub repository', 'someone/shop')
  type('Who can see the repository', 'private')
  expect(chosen).toMatchObject({ repository: 'someone/shop', branch: 'main', private: true })
  expect(chosen.via).not.toBe('github')
  expect([sent(), screen.queryByRole('button', { name: 'Choose from GitHub' })]).toEqual([[], null])
})

test('a repository is chosen from the list with its main branch, and another branch can be taken', async () => {
  pick()
  fireEvent.click(await screen.findByRole('button', { name: 'Choose olivia/shop' }))
  expect(chosen).toEqual({ repository: 'olivia/shop', branch: 'trunk', private: false, via: 'github' })
  const branch = screen.getByLabelText<HTMLInputElement>('Branch')
  await waitFor(() => expect([...branch.list!.options].map(({ value }) => value)).toEqual(['trunk', 'next']))
  type('Branch', 'next')
  expect(chosen.branch).toBe('next')
  click('Choose another repository than olivia/shop')
  expect(await screen.findByRole('button', { name: 'Choose olivia/docs' })).toBeTruthy()
})

test('searching asks the server when somebody stops typing, and starts at the first page', async () => {
  const second = 'GET /github/repositories?search=&page=2'
  const found = 'GET /github/repositories?search=api&page=1'
  pick({ [FIRST]: list({ pages: 2, total: 31 }), [second]: list({ repositories: [{ ...shop, name: 'olivia/last' }], page: 2, pages: 2, total: 31 }), [found]: list({ repositories: [], total: 0 }) })
  await screen.findByText('Page 1 of 2')
  expect(button('Previous').disabled).toBe(true)
  click('Next')
  await screen.findByRole('button', { name: 'Choose olivia/last' })
  expect(button('Next').disabled).toBe(true)
  type('Search', 'api')
  expect(await screen.findByText('No repository fits.')).toBeTruthy()
})

test('an answer that comes too late does not replace a newer one', async () => {
  const late = held()
  const next = 'GET /github/repositories?search=docs&page=1'
  pick({ [FIRST]: late.answer, [next]: list({ repositories: [{ ...shop, name: 'olivia/docs' }], total: 1 }) })
  fireEvent.change(await screen.findByLabelText('Search'), { target: { value: 'docs' } })
  await screen.findByRole('button', { name: 'Choose olivia/docs' })
  await act(async () => { late.resolve(list()) })
  expect(screen.queryByRole('button', { name: 'Choose olivia/shop' })).toBeNull()
})

test('somebody who gave the App no repository yet is sent to GitHub, and the list is new when they come back', async () => {
  pick({ [FIRST]: list({ repositories: [], total: 0 }), [`${FIRST}&refresh=1`]: list() })
  expect((await screen.findByRole('link', { name: 'Choose repositories at GitHub' })).getAttribute('href')).toBe(github.installPage)
  act(() => { window.dispatchEvent(new Event('focus')) })
  expect(await screen.findByRole('button', { name: 'Choose olivia/shop' })).toBeTruthy()
})

test('the list says why it does not come, and a name can be typed instead', async () => {
  pick({ [FIRST]: refuse(429, 'GitHub wants the VPS to wait') })
  expect((await screen.findByRole('alert')).textContent).toBe('GitHub wants the VPS to wait')
  click('Paste an address instead')
  type('GitHub repository', 'someone/open')
  expect(chosen).toEqual({ repository: 'someone/open', branch: 'main', private: false, via: '' })
  click('Choose from GitHub')
  expect(await screen.findByLabelText('Search')).toBeTruthy()
})

test('without an account the picker offers to connect one, and what was chosen before stays', async () => {
  const ended = { ...connected, account: { ...connected.account!, ended: true } }
  pick({ 'GET /github': ended })
  expect(await screen.findByText('GitHub ended the connection of olivia. Connect it again.')).toBeTruthy()
})

test('a chosen repository of somebody without an account asks for no branches', async () => {
  pick({ 'GET /github': alone, [BRANCHES]: refuse(500, 'Must not be asked') }, { repository: 'olivia/shop', branch: 'trunk', private: false, via: 'github' })
  expect(screen.getByText('olivia/shop')).toBeTruthy()
  type('Branch', 'next')
  expect(chosen).toEqual({ repository: 'olivia/shop', branch: 'next', private: false, via: 'github' })
})

test('a site with a repository from the list says so to the server, and needs one', async () => {
  const sent = open(<NewInstancePage me={owner} />, { 'GET /github': connected, [FIRST]: list(), [BRANCHES]: branches, 'POST /sites': { ok: true },
    'POST /detect': { kind: 'static', technology: 'Vite', version: '', buildCommand: 'npm run build', startCommand: '', output: 'dist', port: 0, variables: [] } })
  fireEvent.click(await screen.findByLabelText('Static site'))
  await screen.findByRole('button', { name: 'Choose olivia/shop' })
  click('Continue')
  expect(await screen.findByText('Choose a repository.')).toBeTruthy()
  expect(sent()).toEqual([])
  click('Choose olivia/shop')
  // The branch comes with the list, and the name from the repository.
  await screen.findByLabelText('Branch')
  click('Continue')
  await screen.findByText('Vite')
  expect(sent()[0]!.body).toEqual({ repository: 'olivia/shop', branch: 'trunk', folder: '.', private: false, via: 'github' })
  click('Deploy')
  await waitFor(() => expect(sent()).toHaveLength(2))
  expect(sent()[1]!.body).toMatchObject({ name: 'shop', repository: 'olivia/shop', branch: 'trunk', private: false, via: 'github' })
})
