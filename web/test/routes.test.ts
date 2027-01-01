import { act, renderHook } from '@testing-library/react'
import { expect, test, vi } from 'vitest'
import { goToCloudflare, groupsFor, placeBefore, placeOf, PROJECT_NAME, useRoute } from '../src/app/routes.ts'

function routeAt(hash: string, isOwner = true) {
  location.hash = hash
  const { result, unmount } = renderHook(() => useRoute(isOwner))
  const { page, instance, tab } = result.current
  unmount()
  return [page.id, instance && `${instance.kind} ${instance.name}`, tab]
}
const LIST = ['instances', null, 'overview']

test('the owner gets every page, and others only the instances and their own accounts', () => {
  expect(groupsFor(true).flatMap(({ pages }) => pages.map(({ id }) => id))).toEqual(
    ['overview', 'instances', 'storage', 'backups', 'terminal', 'docker', 'services', 'pool', 'people', 'devices', 'keys', 'events', 'cloudflare', 'github', 'settings'])
  expect(groupsFor(false)).toMatchObject([{ name: 'Resources', pages: [{ id: 'instances' }] }, { name: 'Manage', pages: [{ id: 'keys' }, { id: 'cloudflare' }, { id: 'github' }] }])
})

test('addresses of the owner', () => {
  for (const hash of ['', '#nothing']) expect(routeAt(hash), hash).toEqual(['overview', null, 'overview'])
  expect(routeAt('#settings')[0]).toBe('settings')
  expect(routeAt('#terminal').slice(0, 2)).toEqual(['terminal', null])
  expect(routeAt('#cloudflare/return?code=a/b&state=c').slice(0, 2)).toEqual(['cloudflare', null])
})

test('addresses from before there was one list go on working, also for a member', () => {
  for (const isOwner of [true, false]) {
    for (const hash of ['#instances', '#projects', '#sites']) expect(routeAt(hash, isOwner), hash).toEqual(LIST)
    expect(routeAt('#projects/shop', isOwner)).toEqual(['instances', 'project shop', 'overview'])
    expect(routeAt('#sites/docs', isOwner)).toEqual(['instances', 'site docs', 'overview'])
    expect(routeAt('#projects/shop/stats', isOwner)).toEqual(['instances', 'project shop', 'stats'])
    expect(routeAt('#sites/docs/stats', isOwner)).toEqual(['instances', 'site docs', 'stats'])
    expect(routeAt('#functions/hello/code', isOwner)).toEqual(['instances', 'function hello', 'code'])
    expect(routeAt('#terminal/shop', isOwner)).toEqual(['instances', 'project shop', 'terminal'])
  }
})

test('pages that became a part of another one still lead there', () => {
  expect(routeAt('#stats')).toEqual(['overview', null, 'overview'])
  expect(routeAt('#host')).toEqual(['settings', null, 'resources'])
  expect(routeAt('#settings/resources')).toEqual(['settings', null, 'resources'])
  for (const hash of ['#stats', '#host', '#settings/resources']) expect(routeAt(hash, false)[0], hash).toBe('instances')
})

test('the address of an instance and its tabs leads back to it', () => {
  expect([placeOf({ kind: 'site', name: 'docs' }), placeOf({ kind: 'project', name: 'shop' }, 'overview'), placeOf({ kind: 'project', name: 'shop' }, 'variables')])
    .toEqual(['#sites/docs', '#projects/shop', '#projects/shop/variables'])
  expect(routeAt('#projects/shop/variables')).toEqual(['instances', 'project shop', 'variables'])
})

test('a new instance, and one whose setup goes on', () => {
  const newAt = (hash: string) => {
    location.hash = hash
    const { result, unmount } = renderHook(() => useRoute(false))
    unmount()
    return [result.current.page.id, result.current.isNew, result.current.draft, result.current.instance]
  }
  expect(newAt('#instances')).toEqual(['instances', false, null, null])
  expect(newAt('#instances/new')).toEqual(['instances', true, null, null])
  expect(newAt('#instances/new/shop')).toEqual(['instances', true, 'shop', null])
  expect(newAt('#instances/new/..')).toEqual(['instances', true, null, null])
  // An instance can have this name.
  expect(newAt('#projects/new')).toEqual(['instances', false, null, { kind: 'project', name: 'new' }])
})

test('the way to Cloudflare and back, once and only to pages of the dashboard', () => {
  const backFrom = (hash: string) => { location.hash = hash; goToCloudflare(); expect(location.hash).toBe('#cloudflare'); return placeBefore() }
  expect(backFrom('#sites/docs/domains')).toBe('#sites/docs/domains')
  expect(placeBefore()).toBeNull()
  expect(backFrom('#instances')).toBe('#instances')
  for (const hash of ['', '#cloudflare', '#nothing']) expect(backFrom(hash), hash).toBeNull()
  vi.stubGlobal('sessionStorage', { setItem() { throw new Error('Forbidden') }, getItem() { throw new Error('Forbidden') } })
  expect(backFrom('#instances')).toBeNull()
})

test('who is not the owner gets to nothing of the VPS', () => {
  for (const id of ['keys', 'cloudflare', 'github']) expect(routeAt(`#${id}`, false)[0]).toBe(id)
  for (const hash of ['', '#overview', '#terminal', '#terminal/..', '#settings', '#people', '#stats']) expect(routeAt(hash, false).slice(0, 2), hash).toEqual(['instances', null])
  expect(routeAt('#github/return?code=a/b&state=c', false)[0]).toBe('github')
})

test('names go into addresses of the server, so only good ones are taken', () => {
  for (const name of ['a', 'shop', 'shop-2', 'a'.repeat(30)]) expect(PROJECT_NAME.test(name), name).toBe(true)
  for (const name of ['', '2shop', '-shop', 'shop-', 'Shop', 'sh op', 'shop\n', '..', 'a%2fb', 'a'.repeat(31)]) expect(PROJECT_NAME.test(name), name).toBe(false)
  expect(routeAt('#terminal/../../me').slice(0, 2)).toEqual(['terminal', null])
  for (const hash of ['#sites/%2e%2e', '#projects/..']) expect(routeAt(hash).slice(0, 2), hash).toEqual(['instances', null])
})

test('follows the address', () => {
  const { result } = renderHook(() => useRoute(true))
  act(() => { location.hash = 'sites/docs'; window.dispatchEvent(new Event('hashchange')) })
  expect(result.current).toMatchObject({ page: { id: 'instances' }, instance: { kind: 'site', name: 'docs' } })
})
