import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { expect, test, vi } from 'vitest'
import { PoolPage } from '../src/pages/PoolPage.tsx'
import type { PoolState } from '../src/types.ts'
import { alerted, button, click, dialog, held, noDialog, open, type } from './owner.tsx'
import { cloudflare, noCloudflare, pool } from './samples.ts'
import { refuse, type Answers } from './server.ts'

/** `shown`: a text that says that the state has arrived. */
async function poolPage(state: Partial<PoolState> = {}, more: Answers = {}, shown: RegExp = /account.*ready for your devices/) {
  const sent = open(<PoolPage />, { 'GET /pool': { ...pool, ...state }, ...more })
  await screen.findByText(shown)
  if (state.condition === undefined && !more['POST /pool/open']) await screen.findByTitle('Agent Pool')
  // The page of Agent Pool needs an address each time, which is not what these tests are about.
  return () => sent().filter(({ path }) => path !== '/pool/open')
}
const status = async () => (await screen.findByRole('status')).textContent

function clipboard() {
  const writeText = vi.fn(async (_: string) => {})
  vi.spyOn(navigator.clipboard, 'writeText').mockImplementation(writeText)
  return writeText
}

test('says what Agent Pool is and that it is for one person, before it is turned on', async () => {
  const on = held()
  const sent = await poolPage({ condition: 'off', proxy: false, accounts: 0, domain: '' }, { 'POST /pool/on': on.answer }, /^Agent Pool is off$/)
  screen.getByText(/^Only for the accounts and devices of one person/)
  expect(screen.getByRole('link', { name: 'terms of Anthropic' }).getAttribute('href')).toBe('https://code.claude.com/docs/en/legal-and-compliance')
  expect(screen.queryByTitle('Agent Pool')).toBeNull()
  click('Turn on')
  expect(button('Turn on').disabled).toBe(true)
  click('Turn on')
  on.resolve(refuse(409, 'Node.js is missing')())
  expect(await alerted()).toBe('Node.js is missing')
  expect(button('Turn on').disabled).toBe(false)
  expect(sent()).toEqual([{ method: 'POST', path: '/pool/on', body: undefined }])
})

test('without Node it cannot be turned on, and says when it is tried again', async () => {
  await poolPage({ condition: 'incomplete' }, {}, /^Agent Pool is not complete$/)
  screen.getByText(/The next update tries again/)
  expect(screen.queryByRole('button', { name: 'Turn on' })).toBeNull()
})

test('a version without Agent Pool still removes what an earlier one left', async () => {
  const sent = await poolPage({ condition: 'missing' }, { 'DELETE /pool/domains/agents.example.com': { ok: true }, 'POST /pool/off': { ok: true }, 'POST /pool/erase': { ok: true } }, /comes without Agent Pool/)
  expect(screen.queryByRole('button', { name: /Turn|log|Share/ })).toBeNull()
  click('Remove this domain')
  expect(await status()).toBe('agents.example.com is removed')
  click('Delete everything')
  type('Type "delete" to confirm', 'delete')
  click('Delete', await dialog('Delete everything in Agent Pool?'))
  await waitFor(() => expect(noDialog()).toBeNull())
  expect(sent().map(({ method, path }) => `${method} ${path}`)).toEqual(['DELETE /pool/domains/agents.example.com', 'POST /pool/off', 'POST /pool/erase'])
})

test('the page in the frame can do its work, but not lead the dashboard away', async () => {
  await poolPage()
  const may = (await screen.findByTitle('Agent Pool')).getAttribute('sandbox')!.split(' ')
  expect(may).toEqual(expect.arrayContaining(['allow-scripts', 'allow-same-origin', 'allow-popups', 'allow-popups-to-escape-sandbox']))
  expect(may.filter(one => one.includes('top-navigation'))).toEqual([])
})

test('without a secure context it has only a tab of its own, because the browser would not keep a frame apart', async () => {
  vi.stubGlobal('isSecureContext', false)
  const tab = { opener: window as unknown, close: vi.fn(), location: { replace: vi.fn() } }
  vi.spyOn(window, 'open').mockReturnValue(tab as unknown as Window)
  const sent = open(<PoolPage />, { 'GET /pool': pool, 'POST /pool/open': { url: 'http://10.213.77.1:8788/?pass=one' } })
  await screen.findByText(/^Click Open in a new tab to see and change your accounts\./)
  expect(screen.queryByTitle('Agent Pool')).toBeNull()
  expect(sent()).toEqual([]) // no pass is made that nobody uses
  click('Open in a new tab')
  await waitFor(() => expect(tab.location.replace.mock.calls).toEqual([['http://10.213.77.1:8788/?pass=one']]))
  expect(tab.opener).toBeNull()
  await waitFor(() => expect(button('Open in a new tab').disabled).toBe(false))
})

test('one that does not start shows its log, and can be turned off', async () => {
  const sent = await poolPage({ condition: 'failed' }, { 'POST /pool/off': { ok: true } }, /^Agent Pool does not start$/)
  const [first] = screen.getAllByRole('button', { name: 'View log' })
  first!.click()
  expect(within(await dialog('Log of Agent Pool')).getByLabelText('Log text')).toBeTruthy()
  screen.getAllByRole('button', { name: 'Turn off' }).at(-1)!.click()
  await waitFor(() => expect(sent()).toEqual([{ method: 'POST', path: '/pool/off', body: undefined }]))
})

test.for([
  [{ accounts: 0 }, 'There is no account yet. Click Add account in Agent Pool.'],
  [{ accounts: 1 }, '1 account, ready for your devices. Share says how they connect.'],
  [{ accounts: 1, proxy: false }, '1 account, but the proxy is off, so no device can use it. Start it in Agent Pool.'],
  [{ accounts: 2, proxy: false }, '2 accounts, but the proxy is off, so no device can use them. Start it in Agent Pool.'],
] as const)('says how it is: %o', async ([state, text]) => {
  await poolPage(state, {}, new RegExp(`^${text.replaceAll('.', '\\.')}$`))
})

test('its page is shown at the address that the dashboard gives out, and says why there is none', async () => {
  let tries = 0
  await poolPage({}, { 'POST /pool/open': () => (tries++ ? { url: 'http://localhost:8788/?pass=second' } : refuse(503, 'The update is not finished yet')()) })
  await screen.findByText(/^The update is not finished yet\./)
  click('Try again')
  expect((await screen.findByTitle('Agent Pool')).getAttribute('src')).toBe('http://localhost:8788/?pass=second')
})

test('a tab of its own is opened at once, gets a new address, and is closed when there is none', async () => {
  const tab = { opener: window as unknown, close: vi.fn(), location: { replace: vi.fn() } }
  const opened = vi.spyOn(window, 'open').mockReturnValue(tab as unknown as Window)
  let passes = 0
  await poolPage({}, { 'POST /pool/open': () => (++passes < 3 ? { url: `http://localhost:8788/?pass=${passes}` } : refuse(502, 'Agent Pool does not answer')()) })
  await screen.findByTitle('Agent Pool')
  click('Open in a new tab')
  expect(opened.mock.calls).toEqual([['', '_blank']])
  await waitFor(() => expect(tab.location.replace.mock.calls).toEqual([['http://localhost:8788/?pass=2']]))
  // The other page must not reach back into the dashboard.
  expect(tab.opener).toBeNull()
  await waitFor(() => expect(button('Open in a new tab').disabled).toBe(false))
  click('Open in a new tab')
  expect(await alerted()).toBe('Agent Pool does not answer')
  expect(tab.close).toHaveBeenCalledOnce()
})

test('says so when the browser opens no tab', async () => {
  vi.spyOn(window, 'open').mockReturnValue(null)
  await poolPage()
  click('Open in a new tab')
  expect(await alerted()).toBe('The browser did not open a new tab')
})

test('everything is deleted only after "delete" is typed, and it is turned off before', async () => {
  const sent = await poolPage({}, { 'POST /pool/off': { ok: true }, 'POST /pool/erase': { ok: true } })
  click('Delete everything')
  const ask = await dialog('Delete everything in Agent Pool?')
  within(ask).getByText(/deleted from this VPS, and agents\.example\.com no longer leads here/)
  // The copies outside still have everything, so nobody may take this for the end of a stolen sign-in.
  within(ask).getByText(/Copies outside the VPS keep the sign-ins and device keys, .*until you choose "Delete outside copies".*also end them at Anthropic and OpenAI\./s)
  for (const wrong of ['', 'delet', 'Delete']) {
    type('Type "delete" to confirm', wrong)
    expect(button('Delete', ask).disabled, wrong).toBe(true)
    click('Delete', ask)
  }
  expect(sent()).toEqual([])
  type('Type "delete" to confirm', 'delete')
  click('Delete', ask)
  await waitFor(() => expect(noDialog()).toBeNull())
  expect(sent()).toEqual([{ method: 'POST', path: '/pool/off', body: undefined }, { method: 'POST', path: '/pool/erase', body: { confirm: 'delete' } }])
})

test('deleting from one that is off, and what went wrong with it', async () => {
  const sent = await poolPage({ condition: 'off', domain: '' }, { 'POST /pool/erase': refuse(502, 'Cloudflare does not answer') }, /^Agent Pool is off$/)
  click('Delete everything')
  type('Type "delete" to confirm', 'delete')
  click('Delete', await dialog('Delete everything in Agent Pool?'))
  expect(await alerted()).toBe('Cloudflare does not answer')
  await dialog('Delete everything in Agent Pool?')
  expect(sent().map(({ path }) => path)).toEqual(['/pool/erase'])
})

test('a new key is not lost by closing the form while it is made', async () => {
  const wait = held()
  await poolPage({}, { 'POST /pool/keys': wait.answer })
  const form = await addDevice()
  type('Device name', 'MacBook')
  click('Add', form)
  expect([button('Close', form).disabled, button('Cancel', form).disabled]).toEqual([true, true])
  expect(fireEvent(form, new Event('cancel', { cancelable: true }))).toBe(false) // Esc
  wait.resolve({ key: 'apd-of-the-laptop' })
  expect(button('Close', await dialog('Key for MacBook')).disabled).toBe(false)
})

const share = async () => { click('Share'); return dialog('Share Agent Pool with your devices') }

test('says where devices find it, and copies that', async () => {
  const copied = clipboard()
  await poolPage()
  const box = await share()
  const rows = within(box).getAllByRole('listitem')
  expect(rows.map(row => row.querySelector('code')!.textContent)).toEqual(['http://localhost:8789', 'http://127.0.0.1:3466', 'https://agents.example.com'])
  click('Copy', rows[2])
  expect(await status()).toBe('Copied')
  expect(copied.mock.calls).toEqual([['https://agents.example.com']])
  // One name at a time.
  expect(screen.queryByLabelText('Domain')).toBeNull()
})

test('a name is set, and only one', async () => {
  let domain = ''
  const sent = await poolPage({}, {
    'GET /pool': () => ({ ...pool, domain }), 'GET /cloudflare': cloudflare,
    'PUT /pool/domains/pool.example.com': () => { domain = 'pool.example.com'; return { ok: true } },
  })
  const box = await share()
  expect(within(box).getAllByRole('listitem')).toHaveLength(2)
  type('Domain', ' https://Pool.Example.com/ ')
  click('Set', box)
  await within(box).findByText('https://pool.example.com')
  expect(screen.queryByLabelText('Domain')).toBeNull()
  expect(sent()).toEqual([{ method: 'PUT', path: '/pool/domains/pool.example.com', body: { takeOver: false } }])
})

test('a name of another VPS is taken only after a question', async () => {
  const sent = await poolPage({ domain: '' }, {
    'PUT /pool/domains/pool.example.com': (request: { body: unknown }) => (request.body as { takeOver: boolean }).takeOver ? { ok: true } : Response.json({ error: 'Of another VPS', otherVPS: true }, { status: 409 }),
  })
  await share()
  type('Domain', 'pool.example.com')
  click('Set')
  click('Use it here', await dialog('Use pool.example.com here?'))
  await dialog('Share Agent Pool with your devices')
  expect(sent().map(({ body }) => body)).toEqual([{ takeOver: false }, { takeOver: true }])
})

test('without Cloudflare there is the way to it, and the other addresses still work', async () => {
  await poolPage({ domain: '' }, { 'GET /cloudflare': noCloudflare })
  const box = await share()
  await within(box).findByRole('button', { name: 'Connect Cloudflare' })
  expect(screen.queryByLabelText('Domain')).toBeNull()
  expect(within(box).queryByRole('button', { name: 'Set' })).toBeNull()
  expect(within(box).getAllByRole('listitem')).toHaveLength(2)
  button('Add device', box)
})

test('a name is removed, and that says what stays', async () => {
  const sent = await poolPage({}, { 'DELETE /pool/domains/agents.example.com': { ok: true } })
  const box = await share()
  within(box).getByText(/When you remove it, the keys stay/)
  click('Remove', box)
  expect(await status()).toBe('agents.example.com is removed')
  expect(sent()).toEqual([{ method: 'DELETE', path: '/pool/domains/agents.example.com', body: undefined }])
})

test('one that is off still has its name, which can be removed', async () => {
  const sent = await poolPage({ condition: 'off' }, { 'DELETE /pool/domains/agents.example.com': { ok: true } }, /^agents\.example\.com still leads to Agent Pool/)
  click('Remove this domain')
  await waitFor(() => expect(sent()).toEqual([{ method: 'DELETE', path: '/pool/domains/agents.example.com', body: undefined }]))
})

async function addDevice() { click('Add device', await share()); return dialog('Add device') }

test('a key for a device is shown once, for the place and the tool that the owner picks, and gone after closing', async () => {
  const copied = clipboard()
  const create = held()
  const sent = await poolPage({}, { 'POST /pool/keys': create.answer })
  await addDevice()
  type('Device name', ' MacBook ')
  click('Add')
  expect(button('Add').disabled).toBe(true)
  click('Add')
  create.resolve({ key: 'apd-secret' })
  const key = await dialog('Key for MacBook')
  expect(sent()).toEqual([{ method: 'POST', path: '/pool/keys', body: { name: 'MacBook', weeklyUsd: null } }])
  const text = () => within(key).getByLabelText('Settings to copy').textContent
  expect(JSON.parse(text())).toEqual({ env: { ANTHROPIC_BASE_URL: 'http://localhost:8789', ANTHROPIC_API_KEY: 'apd-secret' } })
  click('Codex', key)
  expect(text()).toContain('"x-api-key" = "apd-secret"')
  type('Where the device is', 'https://agents.example.com')
  expect(text()).toContain('base_url = "https://agents.example.com/backend-api/codex"')
  type('Where the device is', 'http://127.0.0.1:3466')
  click('VS Code', key)
  expect(JSON.parse(`{${text()}}`)).toEqual({ 'claudeCode.environmentVariables': [{ name: 'ANTHROPIC_BASE_URL', value: 'http://127.0.0.1:3466' }, { name: 'ANTHROPIC_API_KEY', value: 'apd-secret' }] })
  click('Copy', key)
  expect(await status()).toBe('Copied')
  click('Copy only the key', key)
  await waitFor(() => expect(copied.mock.calls).toEqual([[text()], ['apd-secret']]))
  click('Close', key)
  await waitFor(() => expect(noDialog()).toBeNull())
  expect(document.body.textContent).not.toContain('apd-secret')
  await addDevice()
  expect(screen.getByLabelText<HTMLInputElement>('Device name').value).toBe('')
})

test('a key can have a limit, and one that is refused leaves the form as it was', async () => {
  const sent = await poolPage({}, { 'POST /pool/keys': refuse(409, 'That device has a key already') })
  await addDevice()
  type('Device name', 'MacBook')
  type('Limit per week, USD', '12.5')
  click('Add')
  expect(await alerted()).toBe('That device has a key already')
  await dialog('Add device')
  expect(screen.getByLabelText<HTMLInputElement>('Device name').value).toBe('MacBook')
  expect(sent().map(({ body }) => body)).toEqual([{ name: 'MacBook', weeklyUsd: 12.5 }])
})
