import { fireEvent, screen, waitFor } from '@testing-library/react'
import { expect, test } from 'vitest'
import { BackupsPage } from '../src/pages/BackupsPage.tsx'
import type { BackupState } from '../src/types.ts'
import { answers } from './samples.ts'
import { refuse, type Answers } from './server.ts'
import { alertText, button, click, dialog, held, row, start, type } from './submitting.tsx'

const state = answers['GET /backups'] as BackupState
const place = state.place!
const zone = Intl.DateTimeFormat().resolvedOptions().timeZone

async function open(more: Answers = {}) {
  const sent = start(<BackupsPage />, more)
  await screen.findByRole('table', { name: 'Backups' })
  return sent
}

test('a schedule is sent as numbers with the time zone of the browser', async () => {
  const sent = await open({ 'PUT /backups': { ok: true } })
  click('Schedule')
  type('Every day at', '04:30')
  type('Keep snapshots for', '14')
  type('Keep outside copies for', '90')
  type('Limit the upload to', '20')
  click('Save')
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  expect(sent()).toEqual([{ method: 'PUT', path: '/backups', body: { time: '04:30', zone, snapshotDays: 14, copyDays: 90, uploadMbit: 20 } }])
})

test('a refused schedule stays open, and Save is blocked while it is sent', async () => {
  const wait = held()
  let isRefused = false
  const sent = await open({ 'PUT /backups': () => isRefused ? refuse(400, 'Choose another hour')() : wait.answer() })
  click('Schedule')
  click('Save')
  expect(button('Save').disabled).toBe(true)
  click('Save')
  expect(sent()).toHaveLength(1)
  wait.release()
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  isRefused = true
  click('Schedule')
  type('Every day at', '05:00')
  click('Save')
  expect(await alertText()).toBe('Choose another hour')
  expect(dialog('Schedule').getByLabelText<HTMLInputElement>('Every day at').value).toBe('05:00')
})

test('Back up now is blocked until the server answered', async () => {
  const wait = held()
  const sent = await open({ 'POST /backups/run': wait.answer })
  click('Back up now')
  expect(button('Back up now').disabled).toBe(true)
  click('Back up now')
  wait.release()
  await screen.findByText('The backup starts now')
  expect(button('Back up now').disabled).toBe(false)
  expect(sent()).toEqual([{ method: 'POST', path: '/backups/run', body: undefined }])
})

test('a new place is connected with what was typed, and its password is shown', async () => {
  const wait = held({ password: 'nine-new-words' })
  const sent = await open({ 'GET /backups': { ...state, place: null }, 'PUT /backups/place': wait.answer })
  click('Set it up')
  type('Service', 'other')
  type('Endpoint', 'https://nas.example.com')
  type('Bucket', 'mine')
  type('Folder', 'home')
  type('Region', 'eu-1')
  type('Access key', 'AK')
  type('Secret key', 'SK')
  click('Connect')
  expect(button('Testing…').disabled).toBe(true)
  wait.release()
  await screen.findByRole('dialog', { name: 'Password of the backups' })
  dialog().getByText('nine-new-words')
  expect(sent()).toEqual([{ method: 'PUT', path: '/backups/place', body: { endpoint: 'https://nas.example.com', region: 'eu-1', bucket: 'mine', folder: 'home', accessKey: 'AK', secretKey: 'SK', password: '' } }])
})

test('a place that does not work says why and keeps the form', async () => {
  await open({ 'PUT /backups/place': refuse(400, 'The key is wrong') })
  click('Outside the VPS')
  click('Change')
  type('Access key', 'AK')
  type('Secret key', 'SK')
  click('Connect')
  expect(await alertText()).toBe('The key is wrong')
  expect(dialog('Change the place').getByLabelText<HTMLInputElement>('Access key').value).toBe('AK')
  expect(button('Connect').disabled).toBe(false)
})

test('a place without its keys does not leave the browser', async () => {
  const sent = await open()
  click('Outside the VPS')
  click('Change')
  click('Connect')
  expect(sent()).toEqual([])
})

test('the password has to be typed back, and a wrong one is refused', async () => {
  let isRight = false
  const wait = held()
  const sent = await open({
    'GET /backups': { ...state, place: { ...place, confirmed: false } },
    'POST /backups/place/confirm': () => isRight ? wait.answer() : refuse(400, 'That is not the password')(),
  })
  click('Show the password')
  await screen.findByRole('dialog', { name: 'Password of the backups' })
  click('I have saved it')
  type('Password', 'wrong')
  click('Confirm')
  expect(await alertText()).toBe('That is not the password')
  isRight = true
  type('Password', 'seven-words')
  click('Confirm')
  expect(button('Setting up…').disabled).toBe(true)
  wait.release()
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  expect(sent().slice(1)).toEqual([
    { method: 'POST', path: '/backups/place/confirm', body: { password: 'wrong' } },
    { method: 'POST', path: '/backups/place/confirm', body: { password: 'seven-words' } },
  ])
})

test('a place that has backups already waits for the owner, who can start new ones', async () => {
  let isWaiting = true
  const sent = await open({
    'GET /backups': () => ({ ...state, place: { ...place, waiting: isWaiting } }),
    'POST /backups/place/start': () => { isWaiting = false; return { ok: true } },
  })
  screen.getByText('Waiting for you')
  click('Choose')
  button('Restore everything')
  click('Start new backups here')
  dialog('Start new backups here?')
  expect(sent()).toEqual([])
  click('Start')
  await waitFor(() => expect(screen.queryByText('Waiting for you')).toBeNull())
  expect(screen.queryByRole('button', { name: 'Start new backups here' })).toBeNull()
  expect(sent()).toEqual([{ method: 'POST', path: '/backups/place/start', body: undefined }])
})

test('Test asks the server, is blocked meanwhile, and says why it failed', async () => {
  const wait = held(undefined)
  const sent = await open({ 'POST /backups/place/test': async () => { await wait.answer(); return refuse(502, 'No route to the bucket')() } })
  click('Outside the VPS')
  click('Test')
  expect(['Test', 'Change', 'Disconnect', 'Restore everything'].map(name => button(name).disabled)).toEqual([true, true, true, true])
  wait.release()
  expect(await alertText()).toBe('No route to the bucket')
  expect(sent()).toEqual([{ method: 'POST', path: '/backups/place/test', body: undefined }])
})

test('disconnecting needs a confirmation, and stays open when it fails', async () => {
  const sent = await open({ 'DELETE /backups/place': refuse(409, 'A copy is running') })
  click('Outside the VPS')
  click('Disconnect')
  const question = dialog('Disconnect this place?')
  click('Cancel', question)
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(sent()).toEqual([])
  click('Disconnect')
  click('Disconnect', dialog('Disconnect this place?'))
  expect(await alertText()).toBe('A copy is running')
  dialog('Disconnect this place?')
  expect(sent()).toEqual([{ method: 'DELETE', path: '/backups/place', body: undefined }])
})

test('restoring everything needs a confirmation', async () => {
  const sent = await open({ 'POST /backups/restore': { ok: true } })
  click('Outside the VPS')
  click('Restore everything')
  expect(sent()).toEqual([])
  dialog('Restore everything?').getByText(/Agent Pool with its sign-ins and device keys/)
  click('Restore', dialog('Restore everything?'))
  await screen.findByText(/^Everything is back/)
  expect(sent()).toEqual([{ method: 'POST', path: '/backups/restore', body: undefined }])
})

test('the outside copies of a deleted project go only after its name is typed', async () => {
  const wait = held()
  const sent = await open({ 'DELETE /projects/gone/copies': wait.answer })
  click('Delete outside copies', row('gone'))
  const question = dialog('Delete the copies of gone?')
  expect(button('Delete', question).disabled).toBe(true)
  type('Type "gone" to confirm', 'gon')
  click('Delete', question)
  expect(sent()).toEqual([])
  type('Type "gone" to confirm', 'gone')
  click('Delete', question)
  expect(button('Delete', question).disabled).toBe(true)
  wait.release()
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  expect(sent()).toEqual([{ method: 'DELETE', path: '/projects/gone/copies', body: { confirm: 'gone' } }])
})

test('the outside copies of Agent Pool can go once it is deleted here', async () => {
  const items = state.items.map(item => item.name === 'pool' ? { ...item, exists: false } : item)
  const sent = await open({ 'GET /backups': { ...state, items }, 'DELETE /backups/folders/pool/copies': { ok: true } })
  for (const name of ['Dashboard', 'Storage']) expect(row(name).queryByRole('button', { name: 'Delete outside copies' })).toBeNull()
  click('Delete outside copies', row('Agent Pool'))
  const question = dialog('Delete the copies of Agent Pool?')
  question.getByText(/All 3 copies .* also end them at Anthropic and OpenAI\./s)
  click('Delete', question)
  expect(sent()).toEqual([])
  type('Type "delete" to confirm', 'delete')
  click('Delete', question)
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  expect(sent()).toEqual([{ method: 'DELETE', path: '/backups/folders/pool/copies', body: { confirm: 'delete' } }])
})

test('the outside copies of Agent Pool stay while it is in use', async () => {
  await open()
  expect(row('Agent Pool').queryByRole('button', { name: 'Delete outside copies' })).toBeNull()
})

test('a snapshot is taken from the row of its project, and a failure is shown', async () => {
  const sent = await open({ 'POST /projects/shop/snapshots': refuse(507, 'The disk is full') })
  click('Take a snapshot', row('shop'))
  expect(await alertText()).toBe('The disk is full')
  expect(sent()).toEqual([{ method: 'POST', path: '/projects/shop/snapshots', body: undefined }])
})

test('a project comes back next to the original under a new name', async () => {
  const sent = await open({ 'POST /projects/shop/restore': { ok: true } })
  click('Restore', row('shop'))
  await screen.findByLabelText('How')
  click('Restore', dialog('Restore shop'))
  expect(sent()).toEqual([])
  type('Name of the instance', 'Shop Old')
  click('Restore', dialog('Restore shop'))
  expect(sent()).toEqual([])
  type('Name of the instance', 'shop-old')
  click('Restore', dialog('Restore shop'))
  await screen.findByText('Restored shop-old')
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(sent()).toEqual([{ method: 'POST', path: '/projects/shop/restore', body: { snapshot: 'auto-1', as: 'shop-old', confirm: '' } }])
})

test('putting a project back in place needs its name typed', async () => {
  const sent = await open({ 'POST /projects/shop/restore': refuse(409, 'The instance is busy') })
  click('Restore', row('shop'))
  await screen.findByLabelText('How')
  type('Go back to', 'snapshot mine')
  type('How', 'back')
  const window = dialog('Restore shop')
  expect(button('Restore', window).disabled).toBe(true)
  type('Type "shop" to confirm', 'sho')
  click('Restore', window)
  expect(sent()).toEqual([])
  type('Type "shop" to confirm', 'shop')
  click('Restore', window)
  expect(await alertText()).toBe('The instance is busy')
  expect(sent()).toEqual([{ method: 'POST', path: '/projects/shop/restore', body: { snapshot: 'mine', as: 'shop', confirm: 'shop' } }])
})

test('an outside copy of a project is never put in place of it', async () => {
  const sent = await open({ 'POST /projects/shop/restore': { ok: true } })
  click('Restore', row('shop'))
  await screen.findByLabelText('How')
  type('How', 'back')
  type('Go back to', 'copy abc')
  expect(screen.queryByLabelText('How')).toBeNull()
  expect(screen.queryByRole('button', { name: 'Delete this snapshot' })).toBeNull()
  type('Name of the instance', 'shop-copy')
  click('Restore', dialog('Restore shop'))
  await screen.findByText('Restored shop-copy')
  expect(sent()).toEqual([{ method: 'POST', path: '/projects/shop/restore', body: { copy: 'abc', as: 'shop-copy', confirm: '' } }])
})

test('a folder is restored from the chosen version only', async () => {
  const sent = await open({ 'POST /backups/folders/dashboard/restore': { ok: true } })
  click('Restore', row('Dashboard'))
  await screen.findByRole('option', { name: /outside copy/ })
  type('Go back to', 'copy abc')
  click('Restore', dialog('Restore Dashboard'))
  await screen.findByText('Restored Dashboard')
  expect(sent()).toEqual([{ method: 'POST', path: '/backups/folders/dashboard/restore', body: { copy: 'abc' } }])
})

test('a snapshot is deleted only after a second question', async () => {
  const sent = await open({ 'DELETE /projects/shop/snapshots/auto-1': { ok: true } })
  click('Restore', row('shop'))
  await screen.findByRole('button', { name: 'Delete this snapshot' })
  click('Delete this snapshot', dialog('Restore shop'))
  expect(sent()).toEqual([])
  click('Delete', dialog('Delete this snapshot?'))
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  expect(sent()).toEqual([{ method: 'DELETE', path: '/projects/shop/snapshots/auto-1', body: undefined }])
})
