import { render, screen, waitFor, within } from '@testing-library/react'
import { expect, test } from 'vitest'
import { VpsResources } from '../src/pages/VpsResources.tsx'
import { MachineFigures } from '../src/pages/MachineFigures.tsx'
import type { Host, Machine } from '../src/types.ts'
import { alerted, button, click, dialog, downloads, held, noDialog, open, type } from './owner.tsx'
import { answers } from './samples.ts'
import { refuse, type Answers } from './server.ts'

const sample = answers['GET /host'] as Host

async function host(more: Answers = {}, shown = 'Resources for the VPS') {
  const sent = open(<VpsResources machine={null} />, more)
  await screen.findByText(shown)
  return sent
}
const field = (label: string) => screen.getByLabelText<HTMLInputElement>(label)

test('new resources are sent as numbers, once, and only when something changed', async () => {
  const save = held()
  const sent = await host({ 'PUT /host': save.answer })
  expect(button('Save').disabled).toBe(true)
  type('vCPU', '6')
  type('Minimum RAM', '3')
  type('Maximum RAM', '12')
  click('Save')
  expect(button('Saving…').disabled).toBe(true)
  expect(button('Undo').disabled).toBe(true)
  click('Saving…')
  save.resolve({ ok: true })
  await waitFor(() => expect(button('Save')).toBeTruthy())
  expect(sent()).toEqual([{ method: 'PUT', path: '/host', body: { cpu: 6, minGB: 3, maxGB: 12, restart: false } }])
  expect(noDialog()).toBeNull()
})

test('Undo brings back what the VPS has', async () => {
  const sent = await host()
  type('vCPU', '6')
  click('Undo')
  expect(field('vCPU').value).toBe('4')
  expect(button('Save').disabled).toBe(true)
  expect(sent()).toEqual([])
})

test('resources that the VPS cannot have do not leave the browser', async () => {
  const sent = await host()
  // At most 12 CPU and 24 GB, whole numbers, and not more at least than at most.
  for (const [label, wrong] of [['vCPU', '13'], ['vCPU', '0'], ['vCPU', '1.5'], ['Maximum RAM', '25'], ['Minimum RAM', '9'], ['Minimum RAM', '']] as const) {
    type(label, wrong)
    click('Save')
    expect(sent(), `${label} ${wrong}`).toEqual([])
    click('Undo')
  }
})

test('a refused change says why and keeps what was typed', async () => {
  await host({ 'PUT /host': refuse(500, 'Hyper-V said no') })
  type('vCPU', '6')
  click('Save')
  expect(await alerted()).toBe('Hyper-V said no')
  expect(field('vCPU').value).toBe('6')
  expect(noDialog()).toBeNull()
})

test('the VPS is shut down only after that is confirmed', async () => {
  const restart = held()
  // As the server does: it refuses as long as it is not told to restart.
  const sent = await host({ 'PUT /host': ({ body }) => ((body as { restart: boolean }).restart ? restart.answer() : refuse(409, 'The VPS has to be off for this')()) })
  const bodies = () => sent().map(({ body }) => body)
  const config = { cpu: 6, minGB: 2, maxGB: 8 }
  type('vCPU', '6')
  click('Save')
  const ask = await dialog('Shut down the VPS and start it again?')
  within(ask).getByText(/^The VPS has to be off for this\. All apps/)
  click('Cancel', ask)
  await waitFor(() => expect(noDialog()).toBeNull())
  expect(bodies()).toEqual([{ ...config, restart: false }])
  click('Save')
  const again = await dialog('Shut down the VPS and start it again?')
  click('Shut down and start', again)
  expect(button('Shut down and start', again).disabled).toBe(true)
  restart.resolve({ ok: true })
  await waitFor(() => expect(noDialog()).toBeNull())
  expect(bodies().slice(1)).toEqual([{ ...config, restart: false }, { ...config, restart: true }])
})

test('with fixed memory, saving as it is gives memory back', async () => {
  const sent = await host({ 'GET /host': { ...sample, status: { ...sample.status!, dynamicMemory: false, minGB: 8 } }, 'PUT /host': { ok: true } })
  expect(field('Minimum RAM').value).toBe('4')
  click('Save')
  await waitFor(() => expect(sent().map(({ body }) => body)).toEqual([{ cpu: 4, minGB: 4, maxGB: 8, restart: false }]))
})

test('where the VPS always has all of its memory, there is one field for it', async () => {
  const fixed = { ...sample, status: { ...sample.status!, os: 'linux', dynamicMemory: false, fixedMemory: true, minGB: 4, maxGB: 4 } }
  const sent = await host({ 'GET /host': fixed, 'PUT /host': { ok: true }, 'POST /host/agent': { file: 'PrivateKey = agent' } })
  expect([field('RAM').value, field('RAM').max]).toEqual(['4', '24'])
  expect(screen.queryByLabelText(/^M..imum RAM$/)).toBeNull()
  expect(document.body.textContent).not.toMatch(/Click Save once|lower minimum|Windows/)
  screen.getByText('The VPS always holds exactly 4 GB and gives nothing back.')
  expect(button('Save').disabled).toBe(true)
  type('RAM', '25')
  click('Save')
  expect(sent()).toEqual([])
  type('RAM', '6')
  click('Save')
  await waitFor(() => expect(sent().map(({ body }) => body)).toEqual([{ cpu: 4, minGB: 6, maxGB: 6, restart: false }]))
  click('Create new key file')
  click('Create file', await dialog('Create a new key file?'))
  expect((await dialog('Key file of the host computer')).textContent).toMatch(/On Linux.*systemctl restart vps-agent/s)
})

test('without the agent nothing can be changed', async () => {
  const sent = await host({ 'GET /host': { ...sample, connected: false } })
  for (const label of ['vCPU', 'Minimum RAM', 'Maximum RAM']) expect(field(label).disabled, label).toBe(true)
  expect(button('Save').disabled).toBe(true)
  expect(sent()).toEqual([])
})

test('a working key of the agent is replaced only after that is confirmed, and the new one is shown once', async () => {
  const offered = downloads()
  const create = held()
  const sent = await host({ 'POST /host/agent': create.answer })
  click('Create new key file')
  click('Cancel', await dialog('Create a new key file?'))
  await waitFor(() => expect(noDialog()).toBeNull())
  expect(sent()).toEqual([])
  click('Create new key file')
  const ask = await dialog('Create a new key file?')
  click('Create file', ask)
  expect(button('Create file', ask).disabled).toBe(true)
  create.resolve({ file: 'PrivateKey = agent' })
  const key = await dialog('Key file of the host computer')
  await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Create a new key file?' })).toBeNull())
  expect(sent()).toEqual([{ method: 'POST', path: '/host/agent', body: undefined }])
  // An agent that does not say its system is from before the others were there.
  expect(key.textContent).toContain('vps-agent.exe')
  expect(key.textContent).not.toContain('sudo')
  expect(await offered.text()).toBe('PrivateKey = agent')
  const link = within(key).getByRole('link', { name: 'Download agent.conf' })
  click('Close', key)
  await waitFor(() => expect(noDialog()).toBeNull())
  expect(offered.isThrownAway(link)).toBe(true)
})

test('the first key file is made without a question, and a failure is said', async () => {
  const create = held()
  const sent = await host({ 'GET /host': { connected: false, status: null }, 'POST /host/agent': create.answer }, 'Connect the host computer')
  click('Create new key file')
  expect(button('Create new key file').disabled).toBe(true)
  create.resolve(refuse(500, 'No free address')())
  expect(await alerted()).toBe('No free address')
  expect(noDialog()).toBeNull()
  expect(button('Create new key file').disabled).toBe(false)
  expect(sent()).toHaveLength(1)
})

test('the temperature is only shown when it is the one of the CPU', () => {
  const shown = (more: Partial<Machine>) => {
    const { container, unmount } = render(<MachineFigures machine={{ cpu: 1, memTotal: 2, memUsed: 1, temperature: null, disks: [], ...more }} />)
    const text = container.textContent
    unmount()
    return text
  }
  expect(shown({ temperature: 61.4, temperatureOf: 'cpu' })).toContain('CPU temperature61°C')
  // An agent of 1.0.0 sends the mainboard.
  const old = shown({ temperature: 28 })
  expect(old).toContain('CPU temperature–Not measured. The programs')
  expect(old).not.toContain('28')
  expect(shown({ noTemperature: 'off' })).toContain('vps temperature on')
  expect(shown({ noTemperature: 'failed' })).toContain('Could not be read')
  expect(shown({ noTemperature: 'unsupported' })).toContain('not supported')
  expect(shown({ noTemperature: 'something new' })).toContain('does not report it')
})

test('a PC that is the VPS itself shows its own figures, and nothing to share out', async () => {
  await host({ 'GET /host': { connected: true, status: { ...sample.status!, whole: true, os: 'linux', dynamicMemory: false, fixedMemory: true } } }, 'This PC is the VPS')
  expect(screen.queryByText('Resources for the VPS')).toBeNull()
  expect(screen.queryByText('Virtual machine')).toBeNull()
  expect(screen.queryByText('Most vCPU you can give')).toBeNull()
  expect(screen.queryByRole('button', { name: 'Save' })).toBeNull()
})
