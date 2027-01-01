import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { beforeEach, describe, expect, test } from 'vitest'
import { groupsFor } from '../src/app/routes.ts'
import { Shell } from '../src/app/Shell.tsx'
import type { PoolState, Snapshot } from '../src/types.ts'
import { ToastProvider } from '../src/ui/toast.tsx'
import { answers, emptyAnswers, emptySnapshot, member, owner, pool, snapshot } from './samples.ts'
import { FakeSocket, refuse, serve, serveSockets, type Answers } from './server.ts'

// `setup.ts` makes a test fail when a page writes to the console, or asks for something that `samples.ts` does not have.

const PAGES = groupsFor(true).flatMap(({ pages }) => pages)
const HASHES = [...PAGES.map(({ id }) => id as string), 
  ...['', '/deployments', '/variables', '/databases', '/domains', '/stats', '/terminal', '/snapshots', '/settings'].map(tab => `projects/shop${tab}`),
  ...['', '/deployments', '/variables', '/domains', '/stats', '/settings'].map(tab => `sites/docs${tab}`),
  'sites/plain', 'terminal/shop', 'instances/new', 'settings/resources']
/** A terminal has a connection of its own instead. */
const WITHOUT_REQUESTS = ['terminal']

beforeEach(serveSockets)

const menu = () => within(screen.getAllByRole('navigation', { name: 'Main navigation' })[0]!)

async function open(hash: string, server: Answers = answers, snap: Snapshot = snapshot) {
  location.hash = hash
  serve(server)
  render(<ToastProvider><Shell me={owner} onSignOut={() => {}} /></ToastProvider>)
  act(() => FakeSocket.to('/ws/live').onmessage!({ data: JSON.stringify(snap) }))
  await waitFor(() => expect(screen.queryByText('Loading…')).toBeNull())
  return within(screen.getByRole('main'))
}

describe('every page', () => {
  test.for(HASHES)('%s, on a VPS in use', async hash => {
    const main = await open(hash)
    const [id, part] = hash.startsWith('settings/') ? ['settings'] : hash.split('/')
    const { name } = PAGES.find(page => page.id === (part ? 'instances' : id))!
    expect(document.title).toBe(`${part === 'new' ? 'New instance: ' : part ? `${part}: ` : ''}${name} | Kerness`)
    expect(menu().getByRole('link', { current: 'page' }).textContent).toBe(name)
    // Every tab of the page.
    for (const tab of main.queryAllByRole('button').filter(button => button.hasAttribute('aria-pressed'))) {
      fireEvent.click(tab)
      expect(tab.getAttribute('aria-pressed')).toBe('true')
      await waitFor(() => expect(screen.queryByText('Loading…')).toBeNull())
    }
    expect(main.queryByText(/undefined|NaN|\[object|Invalid Date|Infinity/)).toBeNull()
  })

  test.for(HASHES)('%s, on a new VPS', async hash => {
    const main = await open(hash, emptyAnswers, emptySnapshot)
    expect(main.queryByText(/undefined|NaN|\[object|Invalid Date|Infinity/)).toBeNull()
  })

  test.for(HASHES.filter(hash => !WITHOUT_REQUESTS.includes(hash)))('%s says why when the server fails', async hash => {
    const main = await open(hash, Object.fromEntries(Object.keys(answers).map(request => [request, refuse(500, 'Something broke')])))
    expect((await main.findAllByText('Something broke')).length).toBeGreaterThan(0)
  })
})

describe('Agent Pool', () => {
  const texts: Record<PoolState['condition'], RegExp> = {
    missing: /^This version comes without Agent Pool$/, incomplete: /^Agent Pool is not complete$/, off: /^Agent Pool is off$/, starting: /^Agent Pool is starting/,
    running: /^3 accounts, ready for your devices/, failed: /^Agent Pool does not start$/,
  }
  test.for(Object.keys(texts) as PoolState['condition'][])('%s, and in the menu unless the VPS comes without it', async condition => {
    const main = await open('pool', { ...answers, 'GET /pool': { ...pool, domain: '', condition }, 'GET /backups': emptyAnswers['GET /backups']! })
    main.getByText(texts[condition])
    const links = menu().getAllByRole('link').map(({ textContent }) => textContent)
    expect(links.includes('Agent Pool')).toBe(condition !== 'missing')
    expect(links).toContain('Services')
  })

  test.for([['its domain', pool.domain, emptyAnswers], ['its accounts', '', answers]] as const)('of an earlier version stays in the menu while there is %s', async ([, domain, { 'GET /backups': backups }]) => {
    await open('overview', { ...answers, 'GET /pool': { ...pool, domain, condition: 'missing' }, 'GET /backups': backups! })
    await waitFor(() => menu().getByRole('link', { name: 'Agent Pool' }))
  })

  test('is in the menu from the start only when it was there the last time', async () => {
    const answer = Promise.withResolvers<PoolState>()
    const links = () => menu().queryAllByRole('link', { name: 'Agent Pool' })
    await open('overview', { ...answers, 'GET /pool': () => answer.promise })
    expect(links()).toHaveLength(0)
    await act(async () => answer.resolve(pool))
    await waitFor(() => expect(links()).toHaveLength(1))
    cleanup()
    await open('overview', { ...answers, 'GET /pool': () => new Promise(() => {}) })
    expect(links()).toHaveLength(1)
  })

  test('stays in the menu while nobody knows', async () => {
    await open('overview', { ...answers, 'GET /pool': refuse(502, 'Not there yet') })
    menu().getByRole('link', { name: 'Agent Pool' })
  })
})

describe('a new version', () => {
  test('shows on the overview and in the menu, and leads to the settings', async () => {
    const main = await open('overview')
    expect(main.getByText(/^Version 1\.2\.0 is available/).textContent).toBe('Version 1.2.0 is available. See what is new')
    expect(main.getByRole('link', { name: 'See what is new' }).getAttribute('href')).toBe('#settings')
    within(menu().getByRole('link', { name: /^Settings/ })).getByRole('img', { name: 'Version 1.2.0 is available' })
  })
  test('is not there when there is none', async () => {
    const main = await open('overview', answers, { ...snapshot, newVersion: '' })
    expect(main.queryByText(/is available/)).toBeNull()
    menu().getByRole('link', { name: 'Settings' })
    expect(menu().queryByRole('img')).toBeNull()
  })
  test('is nothing for a member', async () => {
    location.hash = 'instances'
    serve({ ...answers, 'GET /me': member })
    render(<ToastProvider><Shell me={member} onSignOut={() => {}} /></ToastProvider>)
    await screen.findByRole('table', { name: 'Instances' })
    expect(menu().queryByRole('img')).toBeNull()
    expect(screen.queryByRole('button', { name: /Agent Pool$/ })).toBeNull()
  })
})

/** The page, the button, the row that the button is in or null, and the title of what it opens. */
const DIALOGS: [hash: string, button: string, row: string | null, title: string][] = [
  ['instances', 'Change resources', 'shop', 'Resources of shop'],
  ['instances', 'Publish', 'shop', 'Publish shop'],
  ['instances', 'Stop', 'shop', 'Stop shop?'],
  ['instances', 'Delete', 'shop', 'Delete instance shop?'],
  ['instances', 'Change', 'docs', 'Change docs'],
  ['instances', 'Deploy key', 'docs', 'Deploy key of docs'],
  ['instances', 'Delete', 'docs', 'Delete instance docs?'],
  ['projects/shop/settings', 'Change the app', null, 'Change the app of shop'],
  ['projects/shop/settings', 'Remove the app', null, 'Remove the app from shop?'],
  ['projects/shop/deployments', 'Go back to this', 'Show the price2', 'Go back to version 2?'],
  ['sites/docs/settings', 'Change the site', null, 'Change docs'],
  ['sites/docs/settings', 'Delete instance', null, 'Delete instance docs?'],
  ['sites/docs', 'Open its log', null, 'Log of deployment 3'],
  ['sites/docs/deployments', 'Make live', 'Commit', 'Go to deployment 1?'],
  ['storage', 'App settings', null, 'App settings'],
  ['storage', 'Create bucket', null, 'Create bucket'],
  ['storage', 'Change', 'photos', 'Change photos'],
  ['storage', 'Delete', 'photos', 'Delete bucket photos?'],
  ['backups', 'Schedule', null, 'Schedule'],
  ['backups', 'Restore', 'shop', 'Restore shop'],
  ['backups', 'Restore', 'Dashboard', 'Restore Dashboard'],
  ['backups', 'Delete outside copies', 'gone', 'Delete the copies of gone?'],
  ['settings/resources', 'Create new key file', null, 'Create a new key file?'],
  ['docker', 'View log', 'cache', 'Log of cache'],
  ['services', 'View log', 'broken', 'Log of broken.service'],
  ['services', 'Stop', 'docker', 'Stop docker.service?'],
  ['instances', 'Use Agent Pool', 'blog', 'Use Agent Pool in blog?'],
  ['instances', 'Stop using Agent Pool', 'shop', 'Stop using Agent Pool in shop?'],
  ['backups', 'Restore', 'Agent Pool', 'Restore Agent Pool'],
  ['pool', 'Share', null, 'Share Agent Pool with your devices'],
  ['pool', 'View log', null, 'Log of Agent Pool'],
  ['pool', 'Delete everything', null, 'Delete everything in Agent Pool?'],
  ['people', 'Add person', null, 'Add person'],
  ['people', 'Permissions', 'lan', 'Permissions of lan'],
  ['people', 'Add device', 'lan', 'Add device of lan'],
  ['people', 'Reset password', 'lan', 'Reset the password of lan?'],
  ['people', 'Remove', 'lan', 'Remove lan?'],
  ['devices', 'Add device', null, 'Add device'],
  ['devices', 'VPS address', null, 'VPS address'],
  ['devices', 'Auto-update IP', null, 'Auto-update IP'],
  ['devices', 'Delete', 'phone', 'Delete phone?'],
  ['cloudflare', 'Disconnect', null, 'Disconnect Cloudflare?'],
  ['settings', 'Update', null, 'Update to 1.2.0?'],
]
const OUTSIDE: [button: string, title: string][] = [
  ['Change', 'Change the place'], ['Show password', 'Password of the backups'], ['Restore everything', 'Restore everything?'], ['Disconnect', 'Disconnect this place?'],
]

async function openAndClose(title: string) {
  const dialog = await screen.findByRole<HTMLDialogElement>('dialog', { name: title })
  // What it shows may still have to be loaded.
  await waitFor(() => expect(within(dialog).queryByText('Loading…')).toBeNull())
  await act(async () => {})
  fireEvent.click(within(dialog).getByRole('button', { name: 'Close' }))
  await waitFor(() => expect(screen.queryByRole('dialog', { name: title })).toBeNull())
}

describe('every dialog opens and closes', () => {
  test.for(DIALOGS)('%s: %s (%s)', async ([hash, button, row, title]) => {
    const main = await open(hash)
    const place = row === null ? main : within(main.getAllByRole('row').find(one => one.textContent.startsWith(row))!)
    fireEvent.click(place.getAllByRole('button', { name: button })[0]!)
    await openAndClose(title)
  })
  test.for(OUTSIDE)('backups, outside the VPS: %s', async ([button, title]) => {
    const main = await open('backups')
    fireEvent.click(main.getByRole('button', { name: 'Outside the VPS' }))
    fireEvent.click(main.getByRole('button', { name: button }))
    await openAndClose(title)
  })
  test('Change password', async () => {
    await open('overview')
    fireEvent.click(screen.getAllByRole('button', { name: 'Change password' })[0]!)
    await openAndClose('Change password')
  })
})

describe('the frame', () => {
  test('somebody who is not the owner sees instances and their own accounts only, whatever the address says', async () => {
    location.hash = 'settings'
    serve({ ...answers, 'GET /me': member })
    render(<ToastProvider><Shell me={member} onSignOut={() => {}} /></ToastProvider>)
    await screen.findByRole('table', { name: 'Instances' })
    expect(menu().getAllByRole('link').map(link => link.textContent)).toEqual(['Instances', 'Keys for agents', 'Cloudflare', 'GitHub'])
    expect(FakeSocket.all).toEqual([])
  })

  test('says that the connection is lost, and announces what happened since', async () => {
    await open('overview', { ...answers, 'GET /snapshot': snapshot })
    const live = FakeSocket.to('/ws/live')
    act(() => live.onclose!({ code: 1006 }))
    screen.getByText(/^Connection to the dashboard lost/)
    act(() => live.onmessage!({ data: JSON.stringify({ ...snapshot, lastEvent: { ...snapshot.lastEvent, id: 4, message: 'Started blog' } }) }))
    expect(screen.queryByText(/^Connection to the dashboard lost/)).toBeNull()
    screen.getByText('Started blog')
  })

  test('a terminal says when its session ends, and opens a new one', async () => {
    const main = await open('terminal/shop')
    const first = FakeSocket.to('/ws/projects/shop/terminal')
    first.readyState = FakeSocket.OPEN
    act(() => first.onopen!())
    main.getByText('Connected')
    expect(JSON.parse(first.sent[0]!)).toMatchObject({ t: 'size' })
    act(() => first.onclose!({ code: 1000 }))
    main.getByText('Session closed')
    fireEvent.click(main.getByRole('button', { name: 'Reconnect' }))
    main.getByText('Connecting')
    expect(FakeSocket.to('/ws/projects/shop/terminal')).not.toBe(first)
  })
})
