import { screen, waitFor, within } from '@testing-library/react'
import { expect, test } from 'vitest'
import { DevicesPage } from '../src/pages/DevicesPage.tsx'
import { alerted, button, click, dialog, downloads, held, noDialog, open, row, type } from './owner.tsx'
import { noCloudflare } from './samples.ts'
import { refuse, type Answers } from './server.ts'

async function devices(more: Answers = {}) {
  const sent = open(<DevicesPage />, more)
  await screen.findByRole('table', { name: 'Devices' })
  return sent
}
const field = (label: string) => screen.getByLabelText<HTMLInputElement>(label)

test('a device is added for the chosen person, and its key is shown once', async () => {
  const offered = downloads()
  const add = held()
  const sent = await devices({ 'POST /devices': add.answer })
  click('Add device')
  await screen.findByLabelText('Person')
  type('Device name', 'ipad')
  type('Person', 'p1')
  click('Add')
  expect(button('Add').disabled).toBe(true)
  click('Add')
  add.resolve({ file: 'PrivateKey = ghi' })
  const key = await dialog('Key file of ipad')
  expect(sent()).toEqual([{ method: 'POST', path: '/devices', body: { name: 'ipad', person: 'p1' } }])
  expect(await offered.text()).toBe('PrivateKey = ghi')
  const link = within(key).getByRole('link', { name: 'Download ipad.conf' })
  click('Close', key)
  await waitFor(() => expect(noDialog()).toBeNull())
  expect(offered.isThrownAway(link)).toBe(true)
})

test('a device that the server refuses stays in the form', async () => {
  const sent = await devices({ 'POST /devices': refuse(409, 'A device named phone already exists') })
  click('Add device')
  type('Device name', 'phone')
  click('Add')
  expect(await alerted()).toBe('A device named phone already exists')
  await dialog('Add device')
  expect(field('Device name').value).toBe('phone')
  // Without a choice it is for the owner.
  expect(sent()).toEqual([{ method: 'POST', path: '/devices', body: { name: 'phone', person: 'owner' } }])
})

test('a device is deleted only after its name is typed', async () => {
  let tries = 0
  const sent = await devices({ 'DELETE /devices/phone': () => (tries++ ? { ok: true } : refuse(500, 'WireGuard is stopped')()) })
  click('Delete', await row('phone'))
  const ask = await dialog('Delete phone?')
  for (const wrong of ['', 'phon', 'Phone']) {
    type('Type "phone" to confirm', wrong)
    expect(button('Delete', ask).disabled, wrong).toBe(true)
    click('Delete', ask)
  }
  expect(sent()).toEqual([])
  type('Type "phone" to confirm', 'phone')
  click('Delete', ask)
  expect(await alerted()).toBe('WireGuard is stopped')
  click('Delete', ask)
  await waitFor(() => expect(noDialog()).toBeNull())
  expect(sent()).toEqual(Array(2).fill({ method: 'DELETE', path: '/devices/phone', body: undefined }))
  expect(screen.getByRole('status').textContent).toBe('Deleted phone')
})

test('the device in use cannot be deleted', async () => {
  await devices()
  expect(within(await row('laptop')).queryByRole('button', { name: 'Delete' })).toBeNull()
  // The agent has a name that only the VPS uses.
  expect((await row('Host computer')).textContent).toContain('Runs the VPS')
})

test('the VPS address is loaded, changed and saved', async () => {
  const save = held()
  const sent = await devices({ 'PUT /endpoint': save.answer })
  click('VPS address')
  await waitFor(() => expect(field('Addresses').value).toBe('203.0.113.5'))
  type('Addresses', '203.0.113.9, vps.example.com')
  click('Save')
  expect(button('Save').disabled).toBe(true)
  save.resolve(refuse(400, 'vps is not an address')())
  expect(await alerted()).toBe('vps is not an address')
  await dialog('VPS address')
  expect(field('Addresses').value).toBe('203.0.113.9, vps.example.com')
  expect(sent()).toEqual([{ method: 'PUT', path: '/endpoint', body: { endpoint: '203.0.113.9, vps.example.com' } }])
})

test('a saved VPS address closes the form, and an empty one is not sent', async () => {
  const sent = await devices({ 'PUT /endpoint': { ok: true } })
  click('VPS address')
  await waitFor(() => expect(field('Addresses').value).toBe('203.0.113.5'))
  type('Addresses', '')
  click('Save')
  expect(sent()).toEqual([])
  type('Addresses', 'vps.example.com')
  click('Save')
  await waitFor(() => expect(noDialog()).toBeNull())
  expect(sent()).toHaveLength(1)
})

async function follow(more: Answers) {
  const sent = await devices(more)
  click('Auto-update IP')
  await waitFor(() => expect(field('Domain name').value).toBe('home.example.com'))
  return sent
}

test('Auto-update IP is turned on with what people paste made clean', async () => {
  const sent = await follow({ 'PUT /dyndns': { ok: true } })
  type('Domain name', ' https://Home.example.com/ ')
  click('Save')
  await waitFor(() => expect(noDialog()).toBeNull())
  expect(screen.getByRole('status').textContent).toBe('Auto-update IP is on')
  expect(sent()).toEqual([{ method: 'PUT', path: '/dyndns', body: { name: 'home.example.com', takeOver: false } }])
})

test('what somebody types before the present state is there stays', async () => {
  const dyndns = held()
  const sent = await devices({ 'GET /dyndns': dyndns.answer, 'PUT /dyndns': { ok: true } })
  click('Auto-update IP')
  await dialog('Auto-update IP')
  await waitFor(() => expect(field('Domain name')).toBeTruthy())
  type('Domain name', 'home.example.com')
  dyndns.resolve({ name: '', ip: '', error: null })
  await waitFor(() => expect(button('Save').disabled).toBe(false))
  click('Save')
  await waitFor(() => expect(noDialog()).toBeNull())
  expect(sent()[0]!.body).toEqual({ name: 'home.example.com', takeOver: false })
})

test('an empty domain name turns it off', async () => {
  const sent = await follow({ 'PUT /dyndns': { ok: true } })
  type('Domain name', '')
  click('Save')
  await waitFor(() => expect(noDialog()).toBeNull())
  expect(screen.getByRole('status').textContent).toBe('Auto-update IP is off')
  expect(sent()[0]!.body).toEqual({ name: '', takeOver: false })
})

test('without Cloudflare, Auto-update IP can only be turned off', async () => {
  const sent = await follow({ 'PUT /dyndns': { ok: true }, 'GET /cloudflare': noCloudflare })
  await waitFor(() => expect(button('Save').disabled).toBe(true))
  button('Connect Cloudflare')
  type('Domain name', '')
  click('Save')
  await waitFor(() => expect(noDialog()).toBeNull())
  expect(sent()).toHaveLength(1)
})

test('while it is off, there is nothing to fill in without Cloudflare', async () => {
  await devices({ 'GET /dyndns': { name: '', ip: '', error: null }, 'GET /cloudflare': noCloudflare })
  click('Auto-update IP')
  const form = await dialog('Auto-update IP')
  await waitFor(() => expect(screen.queryByLabelText('Domain name')).toBeNull())
  expect(within(form).queryByRole('button', { name: 'Save' })).toBeNull()
})

test('a domain that Cloudflare refuses stays in the form, which is blocked while it is sent', async () => {
  const save = held()
  await follow({ 'PUT /dyndns': save.answer })
  type('Domain name', 'home.example.net')
  click('Save')
  expect(button('Save').disabled).toBe(true)
  save.resolve(refuse(400, 'That domain is not at Cloudflare')())
  expect(await alerted()).toBe('That domain is not at Cloudflare')
  await dialog('Auto-update IP')
  expect(field('Domain name').value).toBe('home.example.net')
  expect(button('Save').disabled).toBe(false)
})
