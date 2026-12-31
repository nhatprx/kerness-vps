import { act, renderHook } from '@testing-library/react'
import { expect, test, vi } from 'vitest'
import { goToCloudflare, groupsFor, placeBefore, PROJECT_NAME, useRoute } from '../src/app/routes.ts'

function routeAt(hash: string, isOwner = true) {
  location.hash = hash
  const { result, unmount } = renderHook(() => useRoute(isOwner))
  const { page, project, site } = result.current
  unmount()
  return [page.id, project, site]
}

test('the owner gets every page, and others only the projects, the sites and their own accounts', () => {
  expect(groupsFor(true).flatMap(({ pages }) => pages.map(({ id }) => id))).toEqual(
    ['overview', 'stats', 'projects', 'sites', 'storage', 'backups', 'host', 'terminal', 'docker', 'services', 'pool', 'people', 'devices', 'keys', 'events', 'cloudflare', 'github', 'settings'])
  expect(groupsFor(false)).toMatchObject([{ name: 'Resources', pages: [{ id: 'projects' }, { id: 'sites' }] }, { name: 'Manage', pages: [{ id: 'keys' }, { id: 'cloudflare' }, { id: 'github' }] }])
})

test('addresses of the owner', () => {
  expect(routeAt('')).toEqual(['overview', null, null])
  expect(routeAt('#nothing')).toEqual(['overview', null, null])
  expect(routeAt('#settings')).toEqual(['settings', null, null])
  expect(routeAt('#terminal')).toEqual(['terminal', null, null])
  expect(routeAt('#terminal/shop')).toEqual(['terminal', 'shop', null])
  expect(routeAt('#sites/docs')).toEqual(['sites', null, 'docs'])
  expect(routeAt('#projects/shop')).toEqual(['projects', null, null])
  expect(routeAt('#cloudflare/return?code=a/b&state=c')).toEqual(['cloudflare', null, null])
})

test('the way to Cloudflare and back, once and only to pages of the dashboard', () => {
  const backFrom = (hash: string) => { location.hash = hash; goToCloudflare(); expect(location.hash).toBe('#cloudflare'); return placeBefore() }
  expect(backFrom('#sites/docs')).toBe('#sites/docs')
  expect(placeBefore()).toBeNull()
  for (const hash of ['', '#cloudflare', '#nothing']) expect(backFrom(hash), hash).toBeNull()
  vi.stubGlobal('sessionStorage', { setItem() { throw new Error('Forbidden') }, getItem() { throw new Error('Forbidden') } })
  expect(backFrom('#sites')).toBeNull()
})

test('who is not the owner gets to a site and the terminal of a project, and to nothing of the VPS', () => {
  expect(routeAt('#terminal/shop', false)).toEqual(['terminal', 'shop', null])
  expect(routeAt('#keys', false)).toEqual(['keys', null, null])
  expect(routeAt('#cloudflare', false)).toEqual(['cloudflare', null, null])
  expect(routeAt('#sites/docs', false)).toEqual(['sites', null, 'docs'])
  for (const hash of ['', '#overview', '#terminal', '#terminal/..', '#settings', '#people']) expect(routeAt(hash, false), hash).toEqual(['projects', null, null])
  expect(routeAt('#github/return?code=a/b&state=c', false)).toEqual(['github', null, null])
})

test('the app of a project, also for a member', () => {
  for (const isOwner of [true, false]) {
    location.hash = '#projects/shop'
    const { result, unmount } = renderHook(() => useRoute(isOwner))
    expect([result.current.page.id, result.current.app]).toEqual(['projects', 'shop'])
    act(() => { location.hash = '#projects/..'; window.dispatchEvent(new HashChangeEvent('hashchange')) })
    expect(result.current.app).toBeNull()
    unmount()
  }
})

test('the statistics of an instance, also for a member', () => {
  const at = (hash: string, isOwner: boolean) => {
    location.hash = hash
    const { result, unmount } = renderHook(() => useRoute(isOwner))
    unmount()
    const { page, app, site, stats } = result.current
    return [page.id, app ?? site, stats]
  }
  expect(at('#projects/shop/stats', true)).toEqual(['projects', 'shop', true])
  expect(at('#projects/shop/stats', false)).toEqual(['projects', 'shop', true])
  expect(at('#projects/shop', true)).toEqual(['projects', 'shop', false])
  expect(at('#sites/docs/stats', true)).toEqual(['sites', 'docs', true])
  expect(at('#sites/docs/stats', false)).toEqual(['sites', 'docs', true])
  expect(at('#projects/../stats', true)).toEqual(['projects', null, false])
  expect(at('#stats', false)).toEqual(['projects', null, false])
})

test('names go into addresses of the server, so only good ones are taken', () => {
  for (const name of ['a', 'shop', 'shop-2', 'a'.repeat(30)]) expect(PROJECT_NAME.test(name), name).toBe(true)
  for (const name of ['', '2shop', '-shop', 'shop-', 'Shop', 'sh op', 'shop\n', '..', 'a%2fb', 'a'.repeat(31)]) expect(PROJECT_NAME.test(name), name).toBe(false)
  expect(routeAt('#terminal/../../me')).toEqual(['terminal', null, null])
  expect(routeAt('#sites/%2e%2e')).toEqual(['sites', null, null])
})

test('follows the address', () => {
  const { result } = renderHook(() => useRoute(true))
  act(() => { location.hash = 'sites/docs'; window.dispatchEvent(new Event('hashchange')) })
  expect(result.current).toMatchObject({ page: { id: 'sites' }, site: 'docs' })
})
