import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { expect, test } from 'vitest'
import { PeoplePage } from '../src/pages/PeoplePage.tsx'
import { PeopleWithRights } from '../src/pages/Sharing.tsx'
import type { Person, Site } from '../src/types.ts'
import { alerted, button, click, dialog, downloads, held, noDialog, open, row, type } from './owner.tsx'
import { answers, projects } from './samples.ts'
import { refuse, type Answers } from './server.ts'

const added: Answers = {
  'POST /people': { id: 'p3', password: 'first-pass-123' }, 'POST /devices': { file: '[Interface]\nPrivateKey = abc\n' },
}

async function people(more: Answers = {}) {
  const sent = open(<PeoplePage />, more)
  await screen.findByRole('table', { name: 'People' })
  return sent
}
const choose = async (name: string, action: string) => click(action, await row(name))

test('a new person is sent without rights, and the password, the key file and the offer to share come one after the other', async () => {
  const offered = downloads()
  const sent = await people(added)
  click('Add person')
  // Sharing is a step of its own, after the person is there.
  expect(screen.queryByText(/View shows/)).toBeNull()
  type('Name', 'kim')
  click('Add')
  const password = await dialog('Temporary password of kim')
  within(password).getByText('first-pass-123')
  await waitFor(() => expect(sent()).toEqual([
    { method: 'POST', path: '/people', body: { name: 'kim', limits: { projects: 2, cpu: 2, memoryGB: 4, diskGB: 40 }, functionLimits: { count: 10, cpu: 1, memoryGB: 1, diskGB: 5 } } },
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
  const offer = await dialog('Share instances with kim?')
  within(offer).getByText(/^kim sees none of your instances yet/)
  expect(offered.isThrownAway(link)).toBe(true)
  click('Not now', offer)
  await waitFor(() => expect(noDialog()).toBeNull())
  expect(sent()).toHaveLength(2)
  // The next person starts from nothing.
  click('Add person')
  expect(screen.getByLabelText<HTMLInputElement>('Name').value).toBe('')
})

test('the name of the first device fits', async () => {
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
  const sent = await people({ ...added, 'POST /devices': refuse(500, 'The disk is full') })
  click('Add person')
  type('Name', 'kim')
  click('Add')
  expect(await alerted()).toBe('The disk is full')
  const password = await dialog('Temporary password of kim')
  within(password).getByText('first-pass-123')
  click('Next: key file', password)
  await dialog('Share instances with kim?')
  expect(sent().map(({ path }) => path)).toEqual(['/people', '/devices'])
})

const shared = (name: string) => within(screen.getByRole('list', { name: `Shared with ${name}` })).getAllByRole('listitem').map(line => line.querySelector('p')!.textContent)

test('permissions list only what is shared, and each change counts at once', async () => {
  const save = held()
  const list: Person[] = structuredClone(answers['GET /people'] as Person[])
  const sent = await people({ 'GET /people': () => list, 'PUT /people/p1/rights': save.answer })
  await choose('lan', 'Permissions')
  const form = await dialog('Permissions of lan')
  // Also an instance that is gone, so that it can be taken away. Nothing else of the VPS.
  expect(shared('lan')).toEqual(['gone', 'shop'])
  await within(form).findByText('Does not exist any more')
  click('Remove gone')
  expect(button('Remove gone').disabled).toBe(true)
  await waitFor(() => expect(sent()).toEqual([{ method: 'PUT', path: '/people/p1/rights', body: { shop: 'manage' } }]))
  save.resolve(refuse(500, 'Not saved')())
  expect(await alerted()).toBe('Not saved')
  expect(shared('lan')).toEqual(['gone', 'shop'])
  // The newest rights are asked for, not those that the page has known.
  await waitFor(() => expect(button('Remove gone').disabled).toBe(false))
  list[1]!.rights = { shop: 'manage', gone: 'view', blog: 'view' }
  type('Right of shop', 'view')
  await waitFor(() => expect(sent()).toHaveLength(2))
  expect(sent()[1]!.body).toEqual({ shop: 'view', gone: 'view', blog: 'view' })
  click('Done', form)
  await waitFor(() => expect(noDialog()).toBeNull())
})

test('several instances out of a hundred are shared at once, with one right for all of them', async () => {
  const [one] = projects.projects, [site] = answers['GET /sites'] as Site[]
  const names = Array.from({ length: 98 }, (_, i) => `work-${i + 1}`)
  const sent = await people({
    'GET /projects': { ...projects, projects: [...projects.projects, ...names.map(name => ({ ...one!, name, app: null }))] }, 'GET /sites': [site!],
    'PUT /people/p1/rights': { ok: true }, 'PUT /people/p1/site-rights': { ok: true },
  })
  await choose('lan', 'Permissions')
  await waitFor(() => expect(button('Add instances').disabled).toBe(false))
  click('Add instances')
  const pick = await dialog('Share instances with lan')
  const offered = () => within(pick).getAllByRole('listitem').map(line => line.textContent)
  // All but shop, which is shared already.
  expect(offered()).toHaveLength(101)
  expect(offered()).not.toContain('shop App')
  expect(button('Add', pick).disabled).toBe(true)
  const check = (name: string | RegExp) => fireEvent.click(within(pick).getByRole('checkbox', { name }))
  type('Search', 'work-9')
  expect(offered()).toHaveLength(10) // work-9 and work-90 to work-98
  check('All 10 that fit')
  check('work-9 Machine')
  type('Search', '')
  type('Kind', 'Static site')
  expect(offered()).toEqual(['docs Static site'])
  check('docs Static site')
  within(pick).getByText('10 chosen')
  type('Right on all of them', 'manage')
  click('Add 10 instances', pick)
  await dialog('Permissions of lan')
  const nine = names.slice(89)
  expect(sent().map(({ path, body }) => [path, body])).toEqual([
    ['/people/p1/rights', { gone: 'view', shop: 'manage', ...Object.fromEntries(nine.map(name => [name, 'manage'])) }], ['/people/p1/site-rights', { docs: 'manage' }],
  ])
})

test('several shared instances are counted in the list, above their names', async () => {
  const [you, lan, ...others] = answers['GET /people'] as Person[]
  await people({ 'GET /people': [you!, { ...lan!, rights: { a: 'view', b: 'view', c: 'manage' }, siteRights: { d: 'view' } }, ...others] })
  expect((await row('lan')).textContent).toContain('4 instancesa (View), b (View), c (Manage), d (View)')
})

test('the page of an instance shows who has rights on it, and adds and removes people', async () => {
  const sent = open(<PeopleWithRights kind="project" name="shop" owner="owner" />, { 'PUT /people/p1/rights': { ok: true }, 'PUT /people/p2/rights': { ok: true }, 'PUT /people/p4/rights': { ok: true } })
  const list = await screen.findByRole('list', { name: 'People with rights' })
  expect(within(list).getAllByRole('listitem')).toHaveLength(1)
  expect(screen.getByLabelText<HTMLSelectElement>('Right of lan').value).toBe('manage')
  click('Add people')
  const pick = await dialog('Share shop')
  fireEvent.click(within(pick).getByRole('checkbox', { name: 'All people' }))
  click('Add 2 people', pick)
  await waitFor(() => expect(noDialog()).toBeNull())
  // What they have stays, and their own instance is not in it.
  expect(sent().map(({ path, body }) => [path, body])).toEqual([['/people/p2/rights', { shop: 'view' }], ['/people/p4/rights', { shop: 'view' }]])
  click('Remove lan')
  await waitFor(() => expect(sent()).toHaveLength(3))
  expect(sent()[2]).toEqual({ method: 'PUT', path: '/people/p1/rights', body: { gone: 'view' } })
})

test('the person whose instance it is stands there too, and is not offered', async () => {
  open(<PeopleWithRights kind="project" name="blog" owner="dana" />)
  await screen.findByText('Only you and dana can use this instance.')
  screen.getByText('Their own')
  click('Add people')
  expect(within(await dialog('Share blog')).getAllByRole('listitem').map(line => line.textContent)).toEqual(['lan Developer', 'minh Disabled, cannot sign in'])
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
