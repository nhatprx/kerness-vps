import { screen, waitFor } from '@testing-library/react'
import { expect, test, vi } from 'vitest'
import { OpenPortModal } from '../src/pages/OpenPort.tsx'
import { button, click, start, type } from './submitting.tsx'

test('a port of a project opens in a tab of its own', async () => {
  const replace = vi.fn()
  vi.stubGlobal('open', () => ({ opener: window, location: { replace }, close: vi.fn() }))
  const url = 'http://3000-shop.localhost:8791/.vps-control/open?pass=x'
  const sent = start(<OpenPortModal project="shop" onClose={() => {}} />, { 'POST /projects/shop/open/3000': { url } })
  type('Port', '3000')
  click('Open')
  await waitFor(() => expect(replace).toHaveBeenCalledWith(url))
  expect(sent()).toMatchObject([{ method: 'POST', path: '/projects/shop/open/3000' }])
})

test('where it cannot work, it says where it does', () => {
  vi.stubGlobal('location', { ...location, hostname: '10.213.77.1' })
  start(<OpenPortModal project="shop" onClose={() => {}} />)
  screen.getByText('http://localhost:8787')
  expect(screen.queryByRole('button', { name: 'Open' })).toBeNull()
  expect(button('Close')).toBeTruthy()
})
