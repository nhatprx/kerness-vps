import { act, fireEvent, screen } from '@testing-library/react'
import { expect, test, vi } from 'vitest'
import { answers, member } from './samples.ts'
import { recall, remember } from '../src/lib.ts'
import { refuse, serve, type Answers } from './server.ts'

// This file draws the whole dashboard, which stays until the end. Another test of it needs a file of its own.
test('a lost connection is not taken for the end of a session', async () => {
  vi.useFakeTimers()
  document.body.innerHTML = '<div id="root"></div>'
  const server: Answers = { ...answers, 'GET /me': refuse(502, 'Not there yet'), 'GET /login': { asksName: true } }
  const requests = serve(server)
  const pass = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms))
  await act(() => import('../src/main.tsx'))
  await pass(0)
  expect(screen.getByRole('alert').textContent).toBe('Not there yet')
  expect(screen.queryByRole('heading', { name: 'Sign in' })).toBeNull()
  server['GET /me'] = member
  await pass(3000)
  screen.getByRole('table', { name: 'Instances' })
  expect(requests.some(({ path }) => path === '/login')).toBe(false)

  remember('vps-key', 'KEY1')
  // Signing out has to reach the server, or the next person at this computer is still signed in.
  server['POST /logout'] = refuse(502, 'Not there')
  fireEvent.click(screen.getByRole('button', { name: 'Sign out lan' }))
  await pass(0)
  expect(screen.getByRole('alert').textContent).toBe('Could not sign out. Not there')
  screen.getByRole('table', { name: 'Instances' })
  expect(recall('vps-key')).toBe('KEY1')
  server['POST /logout'] = { ok: true }
  fireEvent.click(screen.getByRole('button', { name: 'Sign out lan' }))
  await pass(0)
  screen.getByRole('heading', { name: 'Sign in' })
  expect(recall('vps-key')).toBeNull()
})
