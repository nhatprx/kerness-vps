import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import type { ReactNode } from 'react'
import { expect, test } from 'vitest'
import { InstanceStats, SiteStats } from '../src/pages/InstanceStats.tsx'
import { VpsStats } from '../src/pages/VpsStats.tsx'
import { changeOf, millis, untilFull } from '../src/stats.ts'
import { memoryUsage } from '../src/ui/usage.ts'
import { answers, NOW, statsOf, vpsStats } from './samples.ts'
import { refuse, serve, type Answers } from './server.ts'

const page = async (view: ReactNode, more: Answers = {}) => {
  const requests = serve({ ...answers, ...more })
  render(view)
  await waitFor(() => expect(screen.queryByText('Loading…')).toBeNull())
  return requests
}
const chart = (name: string) => screen.getByRole('region', { name })

test('a project: health with its reasons, the forecast as an estimate, and totals with their change', async () => {
  await page(<InstanceStats project="shop" isOwner />)
  screen.getByText('Trouble')
  screen.getByText('It uses 95% of its RAM')
  expect(screen.getAllByRole('status')[0]!.textContent).toMatch(/shop is expected to run out of RAM .* estimate/)
  expect(chart('Requests').textContent).toContain('1,20020% more than the 24 hours before')
  expect(chart('Failed requests').textContent).toContain('1250% less than the 24 hours before. 1% of all')
  expect(chart('Visitors, estimated').textContent).toContain('None in the 24 hours before')
  expect(chart('Time to answer').textContent).toContain('33 ms3.3 times the 24 hours before. 90% are faster than 900 ms')
  expect(chart('Answers').textContent).toContain('Failed (5xx)12 1%')
  expect(chart('Ports').textContent).toContain('Port 8080100 none failed')
  screen.getByText(/Linux ended 1 program in it/)
  screen.getByText(/There are figures since/)
  const containers = within(await screen.findByRole('table', { name: 'Docker containers in it' }))
  containers.getByText('shop-web-1')
})

test('another time range asks for its figures, and the keyboard reads each point', async () => {
  const requests = await page(<InstanceStats project="shop" isOwner={false} />)
  fireEvent.click(screen.getByRole('button', { name: '7 days' }))
  await waitFor(() => expect(requests.map(({ path }) => path)).toContain('/projects/shop/stats?range=7d'))
  await waitFor(() => expect(chart('Requests').textContent).toContain('the 7 days before'))
  const slider = within(chart('Requests')).getByRole('slider')
  fireEvent.change(slider, { target: { value: '0' } })
  expect(slider.getAttribute('aria-valuetext')).toMatch(/^Requests 400, /)
  fireEvent.blur(slider)
})

test('without anything public there is nothing to count, and the rest is still there', async () => {
  const some = statsOf('24h')
  await page(<InstanceStats project="shop" isOwner />, { 'GET /projects/shop/stats?range=24h': { ...some, totals: { ...some.totals, requests: { value: 0, before: 0 } }, summary: { ...some.summary, isPublished: false } } })
  screen.getByText(/Nothing of it is public/)
  expect(screen.queryByRole('region', { name: 'Requests' })).toBeNull()
  chart('CPU, of its limit')
})

test('a new instance has no data yet, and an error is shown', async () => {
  await page(<InstanceStats project="shop" isOwner />, { 'GET /projects/shop/stats?range=24h': { ...statsOf('24h'), since: 0 } })
  screen.getByText('No data yet')
})

test('an error is shown', async () => {
  await page(<SiteStats site="docs" isOwner />, { 'GET /sites/docs/stats?range=24h': refuse(502, 'The disk is broken') })
  screen.getByText('The disk is broken')
})

test('a site has requests and a disk, but no CPU and RAM', async () => {
  await page(<SiteStats site="docs" isOwner />)
  screen.getByText('Healthy')
  chart('Requests')
  chart('Disk')
  expect(screen.queryByRole('region', { name: 'RAM' })).toBeNull()
  expect(screen.queryByRole('region', { name: 'Ports' })).toBeNull()
})

test('the VPS with all instances, in the order that the owner wants', async () => {
  await page(<VpsStats />)
  expect(screen.getAllByRole('status')[0]!.textContent).toMatch(/The VPS is expected to run out of disk .* The use of shop grows most/)
  expect(screen.getByText('RAM', { selector: 'dt' }).parentElement!.textContent).toContain('5 GB / 6 GB, at most 16 GB, 1 GB more on the disk')
  const table = within(screen.getByRole('table', { name: 'Instances' }))
  const names = () => table.getAllByRole('link').map(({ textContent }) => textContent)
  expect(names()).toEqual(['blog', 'docs', 'shop'])
  const press = (name: string) => fireEvent.click(table.getByRole('button', { name }))
  press('RAM used')
  expect(names()[0]).toBe('shop')
  expect(table.getByRole('columnheader', { name: 'RAM used' }).getAttribute('aria-sort')).toBe('descending')
  press('RAM used') // what is not known stays last
  expect(names()[0]).toBe('shop')
  press('Health')
  expect(names()).toEqual(['shop', 'docs', 'blog'])
  press('Health')
  expect(names()).toEqual(['blog', 'docs', 'shop'])
  fireEvent.change(screen.getByRole('combobox', { name: 'Sort by' }), { target: { value: 'Instance' } })
  expect(names()).toEqual(['blog', 'docs', 'shop'])
  expect(table.getByRole('link', { name: 'docs' }).getAttribute('href')).toBe('#sites/docs/stats')
})

test('a VPS without instances', async () => {
  await page(<VpsStats />, { 'GET /stats?range=24h': { ...vpsStats, instances: [] } })
  screen.getByText('No instances yet')
})

test('changes and times in words', () => {
  expect(changeOf({ value: 1, before: null })).toBeNull()
  expect(changeOf({ value: 0, before: 0 })).toBe('Same as')
  expect(changeOf({ value: 100, before: 99.9 })).toBe('Same as')
  expect(changeOf({ value: 0, before: 5 })).toBe('100% less than')
  expect([0.4, 12, 999, 1500].map(millis)).toEqual(['0.4 ms', '12 ms', '999 ms', '1.5 s'])
  const hours = (n: number) => untilFull(NOW + n * 3_600_000, NOW)
  expect([0.5, 1, 5, 24, 30, 47.9, 100].map(hours)).toEqual(['within an hour', 'in about 1 hour', 'in about 5 hours', 'in about 1 day', 'in about 1 day 6 hours', 'in about 2 days', 'in about 4 days'])
})

test('a VPS that can get more RAM is not called full while it grows', () => {
  const GB = 1024 ** 3
  expect(memoryUsage({ used: 3.4 * GB, total: 4 * GB, ceiling: 16 * GB, swapUsed: 0 }).note).toBeUndefined()
  expect(memoryUsage({ used: 3.8 * GB, total: 4 * GB, ceiling: 16 * GB, swapUsed: 0 }).note?.text).toBe('High')
  expect(memoryUsage({ used: 3.8 * GB, total: 4 * GB, ceiling: 4 * GB, swapUsed: 0 }).note?.text).toBe('Very high')
})
