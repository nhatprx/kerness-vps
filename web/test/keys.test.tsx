import { screen, waitFor, within } from '@testing-library/react'
import { expect, test, vi } from 'vitest'
import { AgentKeys } from '../src/pages/AgentKeys.tsx'
import { CopyForAgent, textForAgent } from '../src/pages/CopyForAgent.tsx'
import { alerted, button, click, dialog, noDialog, open, row, type } from './owner.tsx'
import { developer, member, owner, ownProjects, developerFunctions } from './samples.ts'
import { refuse, type Answers } from './server.ts'

const SECRET = 'krn_ONLYFORTHISTEST'

async function keys(me = owner, more: Answers = {}) {
  const sent = open(<AgentKeys me={me} />, more)
  await screen.findByRole('table', { name: 'Keys for agents' })
  return sent
}
function clipboard() {
  const writeText = vi.fn((_: string) => Promise.resolve())
  vi.spyOn(navigator.clipboard, 'writeText').mockImplementation(writeText)
  return writeText
}

test('the list says what each key reaches', async () => {
  await keys()
  expect((await row('claude-laptop')).textContent).toContain('shopmakes new ones')
  expect((await row('cursor')).textContent).toMatch(/All that you manage.*Never/)
})

test('a new key is for 30 days, for everything and without the private repositories, and is shown once', async () => {
  const copied = clipboard()
  const sent = await keys(owner, { 'POST /keys': { key: SECRET, made: {} } })
  click('Add key')
  within(await dialog('Add key')).getByText(/can read their variables/)
  type('Name', 'cursor')
  type('Your password', 'my password')
  click('Add')
  const shown = await dialog('Key cursor')
  expect(sent()).toEqual([{ method: 'POST', path: '/keys', body: { name: 'cursor', days: 30, all: true, projects: [], mayCreate: true, mayReadGitHub: false, password: 'my password' } }])
  within(shown).getByText(SECRET)
  click('Copy key', shown)
  await waitFor(() => expect(copied).toHaveBeenLastCalledWith(SECRET))
  click('Copy for your agent', shown)
  await waitFor(() => expect(copied).toHaveBeenCalledTimes(2))
  expect(copied.mock.lastCall![0]).not.toContain(SECRET)
  click('Close', shown)
  await waitFor(() => expect(noDialog()).toBeNull())
  expect(document.body.textContent).not.toContain(SECRET)
})

test('a key for some instances names them, and needs one if it makes none', async () => {
  const sent = await keys(developer, { 'GET /projects': ownProjects, 'POST /keys': { key: SECRET, made: {} } })
  click('Add key')
  type('Name', 'one')
  type('Your password', 'my password')
  type('Works for', '7')
  type('Instances', 'some')
  const mine = Object.entries(developer.rights).find(([, right]) => right === 'manage')![0]
  const box = await screen.findByRole('checkbox', { name: mine })
  screen.getByRole('checkbox', { name: /It can make new ones, within your limits/ }).click()
  await waitFor(() => expect(button('Add').disabled).toBe(true))
  box.click()
  await waitFor(() => expect(button('Add').disabled).toBe(false))
  click('Add')
  await dialog('Key one')
  expect(sent()[0]!.body).toMatchObject({ days: 7, all: false, projects: [mine], mayCreate: false })
})

test('somebody without instances of their own cannot make keys that make some', async () => {
  await keys(member)
  click('Add key')
  expect(screen.queryByRole('checkbox', { name: /It can make new ones/ })).toBeNull()
})

test('a wrong password leaves the form open', async () => {
  await keys(owner, { 'POST /keys': refuse(400, 'The current password is wrong') })
  click('Add key')
  type('Name', 'cursor')
  type('Your password', 'wrong')
  click('Add')
  expect(await alerted()).toBe('The current password is wrong')
  expect(screen.getByLabelText<HTMLInputElement>('Name').value).toBe('cursor')
})

test('deleting a key asks first', async () => {
  const sent = await keys(owner, { 'DELETE /keys/k-2': { ok: true } })
  click('Delete', await row('cursor'))
  click('Delete', await dialog('Delete the key cursor?'))
  await waitFor(() => expect(sent()).toEqual([{ method: 'DELETE', path: '/keys/k-2', body: undefined }]))
})

test('the text for an agent names the address, the variable and the instance', async () => {
  const copied = clipboard()
  open(<CopyForAgent project="shop" />)
  click('Copy for your agent')
  await waitFor(() => expect(copied).toHaveBeenCalledWith(textForAgent(location.origin, 'shop')))
  const text = textForAgent('https://dev.example.com', 'shop')
  for (const part of ['https://dev.example.com', '$KERNESS_URL/agents.md', 'KERNESS_KEY', 'the instance "shop"', `%s"\\n' "$KERNESS_KEY"`]) expect(text).toContain(part)
  expect(textForAgent('https://dev.example.com')).toContain('ask me before you make a new one')
})

test('somebody who may only have functions makes keys for those', async () => {
  const sent = await keys(member, { 'GET /projects': { ...ownProjects, projects: [] }, 'GET /sites': [], 'GET /functions': developerFunctions, 'POST /keys': { key: SECRET, made: {} } })
  click('Add key')
  type('Name', 'bot')
  type('Your password', 'my password')
  type('Instances', 'some')
  ;(await screen.findByRole('checkbox', { name: 'mailer' })).click()
  await screen.findByRole('checkbox', { name: /It can make new ones, within your limits/ })
  click('Add')
  await dialog('Key bot')
  expect(sent()[0]!.body).toMatchObject({ projects: ['mailer'], mayCreate: true })
})
