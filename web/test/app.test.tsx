import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { expect, test } from 'vitest'
import { AppPage } from '../src/pages/AppPage.tsx'
import type { App } from '../src/types.ts'
import { app, noApp, ownProjects } from './samples.ts'
import { refuse, type Answers } from './server.ts'
import { alertText, button, click, dialog, row, start, type } from './submitting.tsx'

async function open(more: Answers = {}) {
  const sent = start(<AppPage project="shop" />, more)
  await screen.findByRole('region', { name: 'Databases' })
  return sent
}
const closed = () => waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
const body = { repository: 'someone/shop', branch: 'main', private: true, folder: '.', kind: 'auto', port: 3000, follow: true, env: { API_KEY: null } }

test('a repository is connected with what people paste made clean, and then its key is shown', async () => {
  let now: App = noApp
  const sent = await open({ 'GET /projects/shop/app': () => now, 'PUT /projects/shop/app': () => { now = { ...app, deployments: [], live: 0, key: 'ssh-ed25519 NEW' }; return { ok: true } } })
  click('Connect a repository')
  type('GitHub repository', ' https://github.com/someone/shop.git ')
  type('Who can see the repository', 'private')
  type('Folder', './api/')
  type('Port of the app', '8000')
  click('Add variable')
  type('Name of the variable', ' API_KEY ')
  type('Value of API_KEY', 'one')
  click('Connect', dialog())
  expect(await screen.findByDisplayValue('ssh-ed25519 NEW')).toBeTruthy()
  expect(sent()).toEqual([{ method: 'PUT', path: '/projects/shop/app', body: { ...body, folder: 'api', port: 8000, env: { API_KEY: 'one' } } }])
})

test('a saved value is never shown, and stays unless somebody replaces it', async () => {
  const sent = await open({ 'PUT /projects/shop/app': { ok: true } })
  click('Actions for shop')
  click('Change')
  const value = screen.getByLabelText<HTMLInputElement>('Value of API_KEY')
  expect([value.value, value.placeholder]).toEqual(['', 'Saved. Type to replace it.'])
  fireEvent.click(screen.getByLabelText('Deploy each push to this branch by itself'))
  click('Save', dialog())
  await closed()
  expect(sent()).toEqual([{ method: 'PUT', path: '/projects/shop/app', body: { ...body, follow: false } }])
})

test('the page says what visitors see, how long they waited, and why the last one failed', async () => {
  await open()
  expect(screen.getByText(/Deployment 4 failed: .* within 90 seconds\. The app stays at version 1\./)).toBeTruthy()
  const states = screen.getAllByRole('row').slice(1).map(one => within(one).getAllByRole('cell')[1]!.textContent)
  expect(states).toEqual(['StateFailed', 'StateLive', 'StateReady', 'StateReady'])
  const waited = screen.getAllByRole('row').slice(1).map(one => within(one).getAllByRole('cell')[4]!.textContent)
  expect(waited).toEqual(['Visitors waited–', 'Visitors waitedNone', 'Visitors waited2.3 s', 'Visitors waitedUnder 1 s'])
  click('Open its log')
  expect(await screen.findByText(/The last line/)).toBeTruthy()
})

test('going back asks first, and only versions that are kept can be chosen', async () => {
  const sent = await open({ 'POST /projects/shop/app/version': { ok: true } })
  const names = (number: number) => within(screen.getAllByRole('row')[5 - number]!).getAllByRole('button').slice(1).map(one => one.textContent)
  expect([names(4), names(3), names(2), names(1)]).toEqual([['Log'], ['Log'], ['Log', 'Go back to this'], ['Log']])
  click('Go back to this', within(screen.getAllByRole('row')[3]!))
  expect(sent()).toEqual([])
  click('Go back', dialog())
  await closed()
  expect(sent()).toEqual([{ method: 'POST', path: '/projects/shop/app/version', body: { version: 2 } }])
})

test('databases', async () => {
  const sent = await open({ 'PUT /projects/shop/app/databases/redis': { ok: true }, 'DELETE /projects/shop/app/databases/postgres': { ok: true } })
  expect(screen.getByText('In the variable DATABASE_URL')).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Add PostgreSQL' })).toBeNull()
  click('Add Redis')
  click('Delete', within(screen.getByRole('region', { name: 'Databases' })))
  expect(button('Delete', dialog()).disabled).toBe(true)
  type('Type "postgres" to confirm', 'postgres')
  click('Delete', dialog())
  await closed()
  expect(sent()).toEqual([{ method: 'PUT', path: '/projects/shop/app/databases/redis', body: undefined }, { method: 'DELETE', path: '/projects/shop/app/databases/postgres', body: { confirm: 'postgres' } }])
})

test('removing the app needs its name, and an error stays in sight', async () => {
  await open({ 'DELETE /projects/shop/app': refuse(409, 'The project is busy') })
  click('Remove')
  type('Type "shop" to confirm', 'shop')
  click('Remove', dialog())
  expect(await alertText()).toBe('The project is busy')
  expect(screen.getByRole('dialog')).toBeTruthy()
})

test('a project that is stopped cannot deploy', async () => {
  await open({ 'GET /projects': ownProjects, 'GET /projects/shop/app': { ...app, error: 'The project is stopped' } })
  await screen.findByText(/This project is stopped/)
  expect([button('Deploy now').disabled, button('Add Redis').disabled]).toEqual([true, true])
  expect(row('Show the price')).toBeTruthy()
})
