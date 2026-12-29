import { screen, waitFor, within } from '@testing-library/react'
import { expect, test, vi } from 'vitest'
import { PoolPage } from '../src/pages/PoolPage.tsx'
import type { PoolState } from '../src/types.ts'
import { alerted, button, click, dialog, held, noDialog, open, type } from './owner.tsx'
import { pool } from './samples.ts'
import { refuse, type Answers } from './server.ts'

/** `shown`: a text that says that the state has arrived. */
async function poolPage(state: Partial<PoolState> = {}, more: Answers = {}, shown: RegExp = /^Agent Pool 1\.2\.0\./) {
  const sent = open(<PoolPage />, { 'GET /pool': { ...pool, ...state }, ...more })
  await screen.findByText(shown)
  return sent
}
const missing = { condition: 'missing', version: '', newer: '', hasData: false } as const
const installPage = (more: Answers = {}, state: Partial<PoolState> = {}) => poolPage({ ...missing, ...state }, more, /^Agent Pool lets all your computers/)
const status = async () => (await screen.findByRole('status')).textContent

function clipboard() {
  const writeText = vi.fn(async (_: string) => {})
  vi.spyOn(navigator.clipboard, 'writeText').mockImplementation(writeText)
  return writeText
}

test('installing sends the repository without spaces, and is blocked meanwhile', async () => {
  const install = held()
  const sent = await installPage({ 'POST /pool/install': install.answer })
  type('Repository of Agent Pool', ' other/pool ')
  expect(screen.getByRole('link', { name: 'Open the page at GitHub' }).getAttribute('href')).toBe('https://github.com/other/pool/settings/keys/new')
  click('Install')
  expect(button('Install').disabled).toBe(true)
  click('Install')
  install.resolve(refuse(502, 'GitHub does not know this VPS')())
  expect(await alerted()).toBe('GitHub does not know this VPS')
  expect(button('Install').disabled).toBe(false)
  expect(sent()).toEqual([{ method: 'POST', path: '/pool/install', body: { repository: 'other/pool' } }])
})

test('the key of the VPS can be copied', async () => {
  const copied = clipboard()
  await installPage()
  click('Copy')
  expect(await status()).toBe('Copied')
  expect(copied.mock.calls).toEqual([[pool.publicKey]])
})

test('old accounts are deleted only after "delete" is typed', async () => {
  const sent = await installPage({ 'POST /pool/remove': { ok: true } }, { hasData: true })
  click('Delete accounts')
  const ask = await dialog('Delete the accounts?')
  for (const wrong of ['', 'delet', 'Delete']) {
    type('Type "delete" to confirm', wrong)
    expect(button('Delete', ask).disabled, wrong).toBe(true)
    click('Delete', ask)
  }
  expect(sent()).toEqual([])
  type('Type "delete" to confirm', 'delete')
  click('Delete', ask)
  await waitFor(() => expect(noDialog()).toBeNull())
  expect(sent()).toEqual([{ method: 'POST', path: '/pool/remove', body: { deleteAccounts: true } }])
})

test('removing keeps the accounts unless that is chosen', async () => {
  const remove = held()
  const sent = await poolPage({}, { 'POST /pool/remove': remove.answer })
  click('Remove')
  const ask = await dialog('Remove Agent Pool?')
  click('Remove', ask)
  expect(button('Remove', ask).disabled).toBe(true)
  remove.resolve(refuse(500, 'The VPS is busy')())
  expect(await alerted()).toBe('The VPS is busy')
  await dialog('Remove Agent Pool?')
  expect(sent()).toEqual([{ method: 'POST', path: '/pool/remove', body: { deleteAccounts: false } }])
})

test('removing the accounts too needs "delete" typed', async () => {
  const sent = await poolPage({}, { 'POST /pool/remove': { ok: true } })
  click('Remove')
  const ask = await dialog('Remove Agent Pool?')
  type('Accounts and device keys', 'delete')
  expect(button('Remove', ask).disabled).toBe(true)
  click('Remove', ask)
  expect(sent()).toEqual([])
  type('Type "delete" to confirm', 'delete')
  click('Remove', ask)
  await waitFor(() => expect(noDialog()).toBeNull())
  expect(sent().map(({ body }) => body)).toEqual([{ deleteAccounts: true }])
})

test('a key for a device is shown once, and gone after closing', async () => {
  const copied = clipboard()
  const create = held()
  const sent = await poolPage({}, { 'POST /pool/keys': create.answer })
  click('Create key')
  type('Device name', ' MacBook ')
  click('Create')
  expect(button('Create').disabled).toBe(true)
  click('Create')
  create.resolve({ key: 'sk-pool-secret' })
  const key = await dialog('Key for MacBook')
  expect(sent()).toEqual([{ method: 'POST', path: '/pool/keys', body: { name: 'MacBook' } }])
  const text = () => within(key).getByLabelText('Settings to copy').textContent
  expect(JSON.parse(text())).toEqual({ env: { ANTHROPIC_BASE_URL: 'http://localhost:8789', ANTHROPIC_API_KEY: 'sk-pool-secret' } })
  click('Codex', key)
  expect(text()).toContain('"x-api-key" = "sk-pool-secret"')
  click('Copy', key)
  expect(await status()).toBe('Copied')
  expect(copied.mock.calls).toEqual([[text()]])
  click('Close', key)
  await waitFor(() => expect(noDialog()).toBeNull())
  expect(document.body.textContent).not.toContain('sk-pool-secret')
  click('Create key')
  expect(screen.getByLabelText<HTMLInputElement>('Device name').value).toBe('')
})

test('a key that the server refuses leaves the form as it was', async () => {
  await poolPage({}, { 'POST /pool/keys': refuse(409, 'That device has a key already') })
  click('Create key')
  type('Device name', 'MacBook')
  click('Create')
  expect(await alerted()).toBe('That device has a key already')
  await dialog('Create a key for a device')
  expect(screen.getByLabelText<HTMLInputElement>('Device name').value).toBe('MacBook')
})

test('the address of the Codex sign-in is sent, and stays when it fails', async () => {
  const address = 'http://localhost:1455/auth/callback?code=abc&state=def'
  let tries = 0
  const send = held()
  const sent = await poolPage({}, { 'POST /pool/codex': () => (tries++ ? { ok: true } : send.answer()) })
  click('Finish Codex sign-in')
  click('Send')
  expect(sent()).toEqual([])
  type('Address', address)
  click('Send')
  expect(button('Send').disabled).toBe(true)
  send.resolve(refuse(400, 'The sign-in took too long')())
  expect(await alerted()).toBe('The sign-in took too long')
  expect(screen.getByLabelText<HTMLInputElement>('Address').value).toBe(address)
  click('Send')
  await waitFor(() => expect(noDialog()).toBeNull())
  expect(sent()).toEqual(Array(2).fill({ method: 'POST', path: '/pool/codex', body: { address } }))
})

test('an update is asked for once', async () => {
  const install = held()
  const sent = await poolPage({}, { 'POST /pool/install': install.answer })
  click('Update')
  expect(button('Update').disabled).toBe(true)
  click('Update')
  install.resolve(refuse(500, 'No room on the disk')())
  expect(await alerted()).toBe('No room on the disk')
  expect(sent()).toEqual([{ method: 'POST', path: '/pool/install', body: { repository: 'someone/agent-pool' } }])
})

test('checking for updates says when there is none', async () => {
  const sent = await poolPage({ newer: '' }, { 'POST /pool/check': { ...pool, newer: '' } })
  click('Check for updates')
  expect(await status()).toBe('You have the newest version')
  expect(sent()).toEqual([{ method: 'POST', path: '/pool/check', body: { repository: 'someone/agent-pool' } }])
})

test('the first check for updates connects GitHub first', async () => {
  const check = held()
  const sent = await poolPage({ isConnected: false, newer: '' }, { 'POST /pool/check': check.answer })
  click('Check for updates')
  await dialog('Connect to GitHub')
  expect(sent()).toEqual([])
  type('Repository of Agent Pool', ' other/pool ')
  click('Check')
  expect(button('Check').disabled).toBe(true)
  check.resolve({ ...pool, newer: '2.0.0' })
  await waitFor(() => expect(noDialog()).toBeNull())
  expect(await status()).toBe('Agent Pool 2.0.0 is out')
  expect(sent()).toEqual([{ method: 'POST', path: '/pool/check', body: { repository: 'other/pool' } }])
})

test.for([['stopped', 'Agent Pool is stopped', 'Start', 'start'], ['failing', 'Agent Pool does not start', 'Restart', 'restart']] as const)(
  'a %s Agent Pool can be started', async ([condition, title, name, verb]) => {
    const start = held()
    const sent = await poolPage({ condition }, { 'POST /services': start.answer }, new RegExp(`^${title}$`))
    click(name)
    expect(button(name).disabled).toBe(true)
    click(name)
    start.resolve(refuse(500, 'systemd said no')())
    expect(await alerted()).toBe('systemd said no')
    expect(sent()).toEqual([{ method: 'POST', path: '/services', body: { name: 'agent-pool.service', verb } }])
  })
