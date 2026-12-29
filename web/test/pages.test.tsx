import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { beforeEach, describe, expect, test } from 'vitest'
import { groupsFor } from '../src/app/routes.ts'
import { Shell } from '../src/app/Shell.tsx'
import type { Snapshot } from '../src/types.ts'
import { ToastProvider } from '../src/ui/toast.tsx'
import { answers, emptyAnswers, emptySnapshot, member, owner, pool, snapshot } from './samples.ts'
import { FakeSocket, refuse, serve, serveSockets, type Answers } from './server.ts'

// `setup.ts` makes a test fail when a page writes to the console, or asks for something that `samples.ts` does not have.

const PAGES = groupsFor(true).flatMap(({ pages }) => pages)
const HASHES = [...PAGES.map(({ id }) => id as string), 'sites/docs', 'sites/plain', 'terminal/shop']
/** A terminal has a connection of its own instead. */
const WITHOUT_REQUESTS = ['terminal', 'terminal/shop']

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
    const [id, part] = hash.split('/')
    const { name } = PAGES.find(page => page.id === id)!
    expect(document.title).toBe(`${part ? `${part}: ` : ''}${name} | VPS Control`)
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
  test.for(['missing', 'stopped', 'starting', 'failing'] as const)('%s', async condition => {
    const main = await open('pool', { ...answers, 'GET /pool': { ...pool, condition } })
    main.getByText({ missing: 'Install Agent Pool', stopped: 'Agent Pool is stopped', starting: /^Agent Pool is starting/, failing: 'Agent Pool does not start' }[condition])
  })
})

/** The page, the button, the row that the button is in or null, and the title of what it opens. */
const DIALOGS: [hash: string, button: string, row: string | null, title: string][] = [
  ['overview', 'Restart', null, 'Restart the VPS?'],
  ['overview', 'Shut down', null, 'Shut down the VPS?'],
  ['projects', 'Create project', null, 'Create project'],
  ['projects', 'Change resources', 'shop', 'Resources of shop'],
  ['projects', 'Domains', 'shop', 'Domains of shop'],
  ['projects', 'Stop', 'shop', 'Stop shop?'],
  ['sites', 'Add site', null, 'Add site'],
  ['sites', 'Change', 'docs', 'Change docs'],
  ['sites', 'Domains', 'docs', 'Domains of docs'],
  ['sites', 'Deploy key', 'docs', 'Deploy key of docs'],
  ['sites', 'Delete', 'docs', 'Delete site docs?'],
  ['sites/docs', 'Open its log', null, 'Log of deployment 3'],
  ['sites/docs', 'Make live', 'Commit', 'Go to deployment 1?'],
  ['storage', 'App settings', null, 'App settings'],
  ['storage', 'Create bucket', null, 'Create bucket'],
  ['storage', 'Change', 'photos', 'Change photos'],
  ['storage', 'Delete', 'photos', 'Delete bucket photos?'],
  ['backups', 'Schedule', null, 'Schedule'],
  ['backups', 'Restore', 'shop', 'Restore shop'],
  ['backups', 'Restore', 'Dashboard', 'Restore Dashboard'],
  ['backups', 'Delete outside copies', 'gone', 'Delete the copies of gone?'],
  ['host', 'Create new key file', null, 'Create a new key file?'],
  ['docker', 'View log', 'cache', 'Log of cache'],
  ['services', 'View log', 'broken', 'Log of broken.service'],
  ['services', 'Stop', 'docker', 'Stop docker.service?'],
  ['pool', 'Create key', null, 'Create a key for a device'],
  ['pool', 'Finish Codex sign-in', null, 'Finish Codex sign-in'],
  ['pool', 'View log', null, 'Log of agent-pool'],
  ['pool', 'Remove', null, 'Remove Agent Pool?'],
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
  ['settings', 'Update', null, 'Update to 2026.12.30-900?'],
  ['settings', 'Delete key', null, 'Delete the deploy key?'],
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
  test('a member sees the projects only, whatever the address says', async () => {
    location.hash = 'settings'
    serve({ ...answers, 'GET /me': member })
    render(<ToastProvider><Shell me={member} onSignOut={() => {}} /></ToastProvider>)
    await screen.findByRole('table', { name: 'Project' })
    expect(menu().getAllByRole('link').map(link => link.textContent)).toEqual(['Projects'])
    expect(FakeSocket.all).toEqual([])
  })

  test('says that the connection is lost, and announces what happened since', async () => {
    await open('overview', { ...answers, 'GET /snapshot': snapshot })
    const live = FakeSocket.to('/ws/live')
    act(() => live.onclose!())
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
    act(() => first.onclose!())
    main.getByText('Session closed')
    fireEvent.click(main.getByRole('button', { name: 'Reconnect' }))
    main.getByText('Connecting')
    expect(FakeSocket.to('/ws/projects/shop/terminal')).not.toBe(first)
  })
})
