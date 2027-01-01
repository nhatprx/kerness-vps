import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { expect, test } from 'vitest'
import { InstancesPage } from '../src/pages/InstancesPage.tsx'
import { startOf } from '../src/pages/ProjectForms.tsx'
import { SettingsPage } from '../src/pages/SettingsPage.tsx'
import { ToastProvider } from '../src/ui/toast.tsx'
import { answers, developer, member, owner, ownProjects, projects, settings } from './samples.ts'
import { refuse, serve } from './server.ts'

// Only fields, because the bars in the table have a label too.
const type = (label: string, value: string) => fireEvent.change(screen.getByLabelText(label, { selector: 'input, select, textarea' }), { target: { value } })
const value = (label: string) => screen.getByLabelText<HTMLInputElement>(label).value

async function openSettings(more: object = {}) {
  const requests = serve({ ...answers, ...more })
  render(<ToastProvider><SettingsPage tab="general" machine={null} /></ToastProvider>)
  await screen.findByLabelText('CPU above')
  const saved = () => requests.filter(({ method }) => method === 'PUT').map(({ body }) => body)
  return { saved, save: () => fireEvent.click(screen.getByRole('button', { name: 'Save' })) }
}

test('settings are sent as numbers and without empty lines, and a stored token is kept', async () => {
  const { hasTelegramToken: _, ...stored } = settings
  const { saved, save } = await openSettings({ 'PUT /settings': { ...settings, cpuPercent: 70 } })
  expect([value('CPU above'), value('Chat ID'), value('Bot token'), value('One address per line')]).toEqual(['90', '123', '', 'https://shop.example.com'])
  type('CPU above', '75')
  type('Chat ID', ' 456 ')
  type('One address per line', 'https://a.example.com\n\n  https://b.example.com \n')
  save()
  // What the server made of it is shown, not what was typed.
  await waitFor(() => expect(value('CPU above')).toBe('70'))
  expect(saved()).toEqual([{ ...stored, cpuPercent: 75, telegramChatId: '456', sites: ['https://a.example.com', 'https://b.example.com'] }])
})

test('a new token is sent once, and deleting it is something else than leaving it empty', async () => {
  const { saved, save } = await openSettings({ 'PUT /settings': settings })
  type('Bot token', ' 1:abc ')
  save()
  await waitFor(() => expect(value('Bot token')).toBe(''))
  fireEvent.click(screen.getByRole('button', { name: 'Delete token' }))
  await waitFor(() => expect(saved()).toHaveLength(2))
  expect(saved()).toMatchObject([{ telegramToken: '1:abc' }, { telegramToken: null }])
})

test('settings that the server refuses stay as they were typed', async () => {
  const { save } = await openSettings({ 'PUT /settings': refuse(400, 'That is not an address') })
  type('One address per line', 'nonsense')
  save()
  expect((await screen.findByRole('alert')).textContent).toBe('That is not an address')
  expect(value('One address per line')).toBe('nonsense')
})

test('settings out of range do not leave the browser', async () => {
  const { saved, save } = await openSettings()
  for (const wrong of ['', '5', '101']) {
    type('CPU above', wrong)
    save()
  }
  expect(saved()).toEqual([])
})

async function openInstances(me = owner, list = projects) {
  const requests = serve({ ...answers, 'GET /projects': list, 'POST /projects': { ok: true }, 'DELETE /projects/blog': { ok: true } })
  render(<ToastProvider><InstancesPage me={me} /></ToastProvider>)
  await screen.findByRole('table', { name: 'Instances' })
  const row = (name: string) => within(screen.getAllByRole('row').find(one => one.textContent.startsWith(name))!)
  return { sent: () => requests.filter(({ method }) => method !== 'GET'), row, actions: (name: string) => row(name).getAllByRole('button').slice(1).map(one => one.textContent) }
}

test('an instance is deleted only after its name is typed', async () => {
  const { sent, row } = await openInstances()
  fireEvent.click(row('blog').getByRole('button', { name: 'Delete' }))
  const dialog = within(screen.getByRole('dialog', { name: 'Delete instance blog?' }))
  fireEvent.change(dialog.getByLabelText('Type "blog" to confirm'), { target: { value: 'blog' } })
  fireEvent.click(dialog.getByRole('button', { name: 'Delete' }))
  await waitFor(() => expect(sent()).toEqual([{ method: 'DELETE', path: '/projects/blog', body: { confirm: 'blog' } }]))
})

test('members are offered what their right allows', async () => {
  const { actions } = await openInstances(member, { ...projects, projects: projects.projects.map(one => ({ ...one, canPublish: false })) })
  expect(actions('shop')).toEqual(['Terminal', 'Upload files', 'Statistics', 'Restart', 'Stop'])
  expect(actions('blog')).toEqual(['Statistics'])
  expect(screen.queryByRole('button', { name: 'New instance' })).toBeNull()
})

test('the owner is offered everything, but nothing while an instance is busy', async () => {
  const { actions } = await openInstances()
  expect(actions('shop')).toEqual(['Terminal', 'Upload files', 'Statistics', 'Open in browser', 'Publish', 'Change resources', 'Domains', 'Stop using Agent Pool', 'Restart', 'Stop', 'Delete'])
  expect(actions('blog')).toEqual(['Statistics', 'Publish', 'Change resources', 'Domains', 'Start', 'Delete'])
  expect(actions('new')).toEqual([])
})

test('the owner is told when the VPS has less RAM now than an instance may use', async () => {
  const { row } = await openInstances(undefined, { ...projects, capacity: { ...projects.capacity, memoryGB: 24, memoryNowGB: 2.9 } })
  screen.getByText(/ all limits together\. The VPS has 2\.9 GB now, and gets more when it needs it$/)
  fireEvent.click(row('shop').getByRole('button', { name: 'Change resources' }))
  type('RAM, GB', '2')
  expect(screen.queryByText(/The VPS itself has/)).toBeNull()
  type('RAM, GB', '8')
  screen.getByText(/The VPS itself has 2\.9 GB of RAM now\. .* up to 24 GB/)
})

test('a developer changes and deletes only their own instances, within what is left', async () => {
  const { actions, row, sent } = await openInstances(developer, ownProjects)
  expect(actions('api')).toEqual(['Terminal', 'Upload files', 'Statistics', 'Publish', 'Change resources', 'Domains', 'Restart', 'Stop', 'Delete'])
  expect(actions('shop')).toEqual(['Statistics', 'Publish', 'Start'])
  within(screen.getByLabelText('What you may use')).getByText('1 / 3')
  // The own limit of the instance counts as free for itself.
  fireEvent.click(row('api').getByRole('button', { name: 'Change resources' }))
  expect(screen.getByLabelText<HTMLInputElement>('CPU', { selector: 'input' }).max).toBe('4')
  expect(sent()).toEqual([])
})

test('a limit is the most that an instance can use, and more than the VPS has may be promised', async () => {
  const { row, sent } = await openInstances(undefined, { ...projects, capacity: { ...projects.capacity, cpu: 8, diskGB: 100 } })
  fireEvent.click(row('shop').getByRole('button', { name: 'Change resources' }))
  screen.getByText(/^This is the most that the instance can use\. Nothing is kept aside for it/)
  expect(screen.queryByText(/^With this, up to/)).toBeNull()
  // One instance cannot have more than the VPS, but all together can.
  expect(screen.getByLabelText<HTMLInputElement>('CPU', { selector: 'input' }).max).toBe('8')
  type('CPU', '8')
  screen.getByText(/^With this, up to 12 CPU are promised in all, which is more than the VPS has/)
  expect(sent()).toEqual([])
})

test('a start for an instance leaves something for the others that somebody can still make', () => {
  const vps = { cpu: 8, memoryGB: 16, diskGB: 100 }
  expect(startOf(vps)).toEqual({ cpu: 2, memoryGB: 2, diskGB: 20 })
  expect(startOf({ cpu: 2, memoryGB: 4, diskGB: 40 }, { projects: 2, cpu: 2, memoryGB: 4, diskGB: 40 })).toEqual({ cpu: 1, memoryGB: 2, diskGB: 20 })
  expect(startOf({ cpu: 1, memoryGB: 1, diskGB: 8 }, { projects: 3, cpu: 1, memoryGB: 1, diskGB: 8 })).toEqual({ cpu: 1, memoryGB: 1, diskGB: 5 })
})

test('a developer who has used everything is told, and cannot create', async () => {
  await openInstances({ ...developer, limits: { projects: 1, cpu: 4, memoryGB: 4, diskGB: 60 } }, ownProjects)
  expect(screen.getByRole<HTMLButtonElement>('button', { name: 'New instance' }).disabled).toBe(true)
  screen.getByText(/^You have used what you were given/)
})
