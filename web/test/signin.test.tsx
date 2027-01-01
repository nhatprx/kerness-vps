import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { expect, test, vi } from 'vitest'
import { Login } from '../src/app/Login.tsx'
import { ChoosePassword } from '../src/app/Password.tsx'
import { answers, member, projects } from './samples.ts'
import { remember } from '../src/lib.ts'
import { refuse, serve, type Answers } from './server.ts'

const type = (label: string, value: string) => fireEvent.change(screen.getByLabelText(label), { target: { value } })
const button = (name: string) => screen.getByRole<HTMLButtonElement>('button', { name })

test('a device of the owner is only asked for the password', async () => {
  const onDone = vi.fn()
  const requests = serve({ 'GET /login': { asksName: false }, 'POST /login': { key: 'KEY1' } })
  render(<Login onDone={onDone} />)
  await screen.findByRole('heading', { name: 'Sign in' })
  expect(screen.queryByLabelText('Name')).toBeNull()
  expect(button('Sign in').disabled).toBe(true)
  type('Password', 'right password')
  fireEvent.click(button('Sign in'))
  await waitFor(() => expect(onDone).toHaveBeenCalledOnce())
  expect(requests.at(-1)).toEqual({ method: 'POST', path: '/login', body: { name: '', password: 'right password' } })
})

test('a wrong password is said, and has to be typed again', async () => {
  const onDone = vi.fn()
  serve({ 'GET /login': { asksName: true }, 'POST /login': refuse(401, 'Wrong name or password') })
  render(<Login onDone={onDone} />)
  await screen.findByLabelText('Name')
  type('Password', 'wrong')
  type('Name', ' ')
  expect(button('Sign in').disabled).toBe(true)
  type('Name', 'lan')
  fireEvent.click(button('Sign in'))
  expect((await screen.findByRole('alert')).textContent).toBe('Wrong name or password')
  expect(screen.getByLabelText<HTMLInputElement>('Password').value).toBe('')
  expect(screen.getByLabelText<HTMLInputElement>('Name').value).toBe('lan')
  expect(button('Sign in').disabled).toBe(true)
  expect(onDone).not.toHaveBeenCalled()
})

test('asks again what to ask for, instead of leaving out the name', async () => {
  vi.useFakeTimers()
  const server: Answers = { 'GET /login': refuse(500, 'Broken') }
  const requests = serve(server)
  render(<Login onDone={() => {}} />)
  const pass = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms))
  await pass(0)
  expect(screen.getByRole('alert').textContent).toBe('Broken')
  expect(screen.queryByLabelText('Password')).toBeNull()
  server['GET /login'] = { asksName: true }
  await pass(3000)
  screen.getByLabelText('Name')
  screen.getByLabelText('Password')
  expect(screen.queryByRole('alert')).toBeNull()
  await pass(10_000)
  expect(requests).toHaveLength(2)
})

test('a new password is only sent when it was typed the same twice', async () => {
  const onDone = vi.fn()
  const requests = serve({ 'PUT /me/password': { key: 'KEY1' } })
  render(<ChoosePassword onDone={onDone} />)
  type('Temporary password', 'temporary')
  type('New password', 'long enough 1')
  type('New password again', 'long enough 2')
  fireEvent.click(button('Save'))
  expect((await screen.findByRole('alert')).textContent).toBe('The two new passwords are not the same')
  expect(requests).toEqual([])
  type('New password again', 'long enough 1')
  fireEvent.click(button('Save'))
  await waitFor(() => expect(onDone).toHaveBeenCalledOnce())
  expect(requests).toEqual([{ method: 'PUT', path: '/me/password', body: { current: 'temporary', password: 'long enough 1' } }])
})

// The whole way through main.tsx: no session, sign in, choose a password, use the dashboard, and lose the session.
test('from the sign-in to the dashboard and back', async () => {
  document.body.innerHTML = '<div id="root"></div>'
  const server: Answers = {
    'GET /domains': answers['GET /domains']!, 'GET /sites': [], 'GET /functions': answers['GET /functions']!, 'GET /own-domains': [], 'GET /health': [], 'GET /second-step': answers['GET /second-step']!, 'GET /projects': { ...projects, capacity: { cpu: 0, memoryGB: 0, memoryNowGB: 0, diskGB: 0, diskFreeGB: 0 } },
    'GET /me': refuse(401, 'Sign in first'), 'GET /login': { asksName: true }, 'POST /login': { key: 'KEY1' }, 'PUT /me/password': { key: 'KEY2' },
  }
  serve(server)
  await act(() => import('../src/main.tsx'))
  await screen.findByRole('heading', { name: 'Sign in' })
  type('Name', 'lan')
  type('Password', 'temporary')
  server['GET /me'] = (_: unknown, key: string | null) => (key === 'KEY1' ? { ...member, mustChoosePassword: true } : refuse(401, 'Sign in first')())
  fireEvent.click(button('Sign in'))

  await screen.findByRole('heading', { name: 'Choose your password' })
  for (const label of ['Temporary password', 'New password', 'New password again']) type(label, 'long enough 1')
  server['GET /me'] = (_: unknown, key: string | null) => (key === 'KEY2' ? member : refuse(401, 'Sign in first')())
  fireEvent.click(button('Save'))

  await screen.findByRole('table', { name: 'Instances' })
  expect(screen.getByRole('button', { name: 'Sign out lan' })).toBeTruthy()

  server['PUT /me/password'] = refuse(401, 'Sign in first')
  fireEvent.click(button('Change password'))
  type('Current password', 'long enough 1')
  type('New password', 'long enough 2')
  type('New password again', 'long enough 2')
  fireEvent.click(button('Save'))
  await screen.findByRole('heading', { name: 'Sign in' })
  expect(screen.queryByRole('table')).toBeNull()

  // Somebody signs in in another tab. The browser tells this one.
  remember('vps-key', 'KEY2')
  act(() => { window.dispatchEvent(new StorageEvent('storage', { key: 'vps-key', newValue: 'KEY2' })) })
  await screen.findByRole('table', { name: 'Instances' })
})
