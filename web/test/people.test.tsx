import { screen, waitFor, within } from '@testing-library/react'
import { expect, test } from 'vitest'
import { PeoplePage } from '../src/pages/PeoplePage.tsx'
import { alerted, button, click, dialog, downloads, held, noDialog, open, row, type } from './owner.tsx'
import { refuse, type Answers } from './server.ts'

const added: Answers = {
  'POST /people': { id: 'p3', password: 'first-pass-123' }, 'PUT /people/p3/rights': { ok: true }, 'POST /devices': { file: '[Interface]\nPrivateKey = abc\n' },
}

async function people(more: Answers = {}) {
  const sent = open(<PeoplePage />, more)
  await screen.findByRole('table', { name: 'People' })
  return sent
}
const choose = async (name: string, action: string) => click(action, await row(name))

test('a new person is sent with the chosen rights, and the password and the key file are shown once, one after the other', async () => {
  const offered = downloads()
  const sent = await people(added)
  click('Add person')
  await screen.findByLabelText('shop')
  type('Name', 'kim')
  type('shop', 'manage')
  type('blog', 'view')
  type('new', 'view')
  type('new', '')
  click('Add')
  const password = await dialog('Temporary password of kim')
  within(password).getByText('first-pass-123')
  await waitFor(() => expect(sent()).toEqual([
    { method: 'POST', path: '/people', body: { name: 'kim', limits: { projects: 2, cpu: 2, memoryGB: 4, diskGB: 40 }, functionLimits: { count: 10, cpu: 1, memoryGB: 1, diskGB: 5 } } },
    { method: 'PUT', path: '/people/p3/rights', body: { shop: 'manage', blog: 'view' } },
    { method: 'POST', path: '/devices', body: { name: 'kim-first', person: 'p3' } },
  ]))
  // The key waits until the password has been seen.
  expect(screen.queryByRole('dialog', { name: 'Key file of kim-first' })).toBeNull()
  click('Next: key file', password)
  const key = await dialog('Key file of kim-first')
  expect(screen.queryByText('first-pass-123')).toBeNull()
  const link = within(key).getByRole('link', { name: 'Download kim-first.conf' })
  expect(link.getAttribute('download')).toBe('kim-first.conf')
  expect(await offered.text()).toBe('[Interface]\nPrivateKey = abc\n')
  expect(offered.isThrownAway(link)).toBe(false)
  click('Close', key)
  await waitFor(() => expect(noDialog()).toBeNull())
  expect(offered.isThrownAway(link)).toBe(true)
  // The next person starts from nothing.
  click('Add person')
  expect(screen.getByLabelText<HTMLInputElement>('Name').value).toBe('')
})

test('a person without rights gets none sent, only the first device', async () => {
  const sent = await people(added)
  click('Add person')
  type('Name', 'a-name-that-is-thirty-one-chars')
  click('Add')
  await waitFor(() => expect(sent().map(({ path }) => path)).toEqual(['/people', '/devices']))
  // A device name has at most 31 letters too.
  expect(sent()[1]!.body).toEqual({ name: 'a-name-that-is-thirty-on-first', person: 'p3' })
})

test('a person that the server refuses stays in the form, which is blocked while it is sent', async () => {
  const first = held()
  const sent = await people({ 'POST /people': first.answer })
  click('Add person')
  type('Name', 'lan')
  click('Add')
  expect(button('Add').disabled).toBe(true)
  click('Add')
  first.resolve(refuse(409, 'A person named lan already exists')())
  expect(await alerted()).toBe('A person named lan already exists')
  expect(screen.getByLabelText<HTMLInputElement>('Name').value).toBe('lan')
  expect(button('Add').disabled).toBe(false)
  expect(sent()).toHaveLength(1)
})

test('a name that the server cannot take does not leave the browser', async () => {
  const sent = await people()
  click('Add person')
  for (const wrong of ['', 'Kim', '-kim', 'kim lee']) {
    type('Name', wrong)
    click('Add')
  }
  expect(sent()).toEqual([])
})

test('the password is still shown when the step after it fails', async () => {
  const sent = await people({ ...added, 'PUT /people/p3/rights': refuse(500, 'The disk is full') })
  click('Add person')
  await screen.findByLabelText('shop')
  type('Name', 'kim')
  type('shop', 'view')
  click('Add')
  expect(await alerted()).toBe('The disk is full')
  const password = await dialog('Temporary password of kim')
  within(password).getByText('first-pass-123')
  click('Next: key file', password)
  await waitFor(() => expect(noDialog()).toBeNull())
  expect(sent().map(({ path }) => path)).toEqual(['/people', '/people/p3/rights'])
})

test('permissions are sent as a whole, also without the instance that is gone', async () => {
  const save = held()
  const sent = await people({ 'PUT /people/p1/rights': save.answer })
  await choose('lan', 'Permissions')
  await screen.findByLabelText('blog')
  type('blog', 'view')
  type('gone', '')
  click('Save')
  expect(button('Save').disabled).toBe(true)
  save.resolve(refuse(500, 'Not saved')())
  expect(await alerted()).toBe('Not saved')
  await dialog('Permissions of lan')
  expect(button('Save').disabled).toBe(false)
  click('Save')
  expect(sent()).toEqual(Array(2).fill({ method: 'PUT', path: '/people/p1/rights', body: { shop: 'manage', blog: 'view' } }))
})

test('a device added here belongs to that person, and its key is shown once', async () => {
  const offered = downloads()
  const sent = await people({ 'POST /devices': { file: 'PrivateKey = def' } })
  await choose('lan', 'Add device')
  type('Device name', 'ipad')
  click('Add')
  const key = await dialog('Key file of ipad')
  expect(sent()).toEqual([{ method: 'POST', path: '/devices', body: { name: 'ipad', person: 'p1' } }])
  expect(await offered.text()).toBe('PrivateKey = def')
  const link = within(key).getByRole('link', { name: 'Download ipad.conf' })
  click('Close', key)
  await waitFor(() => expect(noDialog()).toBeNull())
  expect(offered.isThrownAway(link)).toBe(true)
})

test('a password is reset only after it is confirmed, and the new one is shown once', async () => {
  const reset = held()
  const sent = await people({ 'POST /people/p1/password': reset.answer })
  await choose('lan', 'Reset password')
  expect(sent()).toEqual([])
  const ask = await dialog('Reset the password of lan?')
  click('Reset', ask)
  expect(button('Reset', ask).disabled).toBe(true)
  reset.resolve({ password: 'new-pass-456' })
  const shown = await dialog('Temporary password of lan')
  within(shown).getByText('new-pass-456')
  expect(sent()).toEqual([{ method: 'POST', path: '/people/p1/password', body: undefined }])
  click('Done', shown)
  await waitFor(() => expect(noDialog()).toBeNull())
  expect(screen.queryByText('new-pass-456')).toBeNull()
})

/** Who, what, the title of the question, its button, and the request. */
const CONFIRMED: [who: string, action: string, title: string, confirm: string, method: string, path: string, body: unknown][] = [
  ['admin', 'Sign out everywhere', 'Sign out everywhere?', 'Sign out', 'POST', '/people/owner/sign-out', undefined],
  ['lan', 'Sign out everywhere', 'Sign lan out everywhere?', 'Sign out', 'POST', '/people/p1/sign-out', undefined],
  ['lan', 'Disable', 'Disable lan?', 'Disable', 'PUT', '/people/p1/state', { disabled: true }],
]

test.for(CONFIRMED)('%s: %s asks first, says why when it fails, and can try again', async ([who, action, title, confirm, method, path, body]) => {
  let tries = 0
  const sent = await people({ [`${method} ${path}`]: () => (tries++ ? { ok: true } : refuse(500, 'Something broke')()) })
  await choose(who, action)
  click('Cancel', await dialog(title))
  await waitFor(() => expect(noDialog()).toBeNull())
  expect(sent()).toEqual([])
  await choose(who, action)
  click(confirm, await dialog(title))
  expect(await alerted()).toBe('Something broke')
  click(confirm, await dialog(title))
  await waitFor(() => expect(noDialog()).toBeNull())
  expect(sent()).toEqual(Array(2).fill({ method, path, body }))
})

test('a disabled person is enabled without a question', async () => {
  const sent = await people({ 'PUT /people/p2/state': { ok: true } })
  await choose('minh', 'Enable')
  expect((await screen.findByRole('status')).textContent).toBe('minh can sign in again')
  expect(noDialog()).toBeNull()
  expect(sent()).toEqual([{ method: 'PUT', path: '/people/p2/state', body: { disabled: false } }])
})

test('a person is removed only after the name is typed', async () => {
  const sent = await people({ 'DELETE /people/p1': { ok: true } })
  await choose('lan', 'Remove')
  const ask = await dialog('Remove lan?')
  for (const wrong of ['', 'la', 'Lan', 'minh']) {
    type('Type "lan" to confirm', wrong)
    expect(button('Remove', ask).disabled, wrong).toBe(true)
    click('Remove', ask)
  }
  expect(sent()).toEqual([])
  type('Type "lan" to confirm', 'lan')
  click('Remove', ask)
  await waitFor(() => expect(noDialog()).toBeNull())
  expect(sent()).toEqual([{ method: 'DELETE', path: '/people/p1', body: undefined }])
})
