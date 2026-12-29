import type { Page } from '@playwright/test'
import { expect, lookLike, LOOKS, open, test } from './fixtures.ts'

// There is no release for this build, and no host computer. The browser gets the answers of a VPS that has both.
async function serveVersions(page: Page) {
  const at = Date.now()
  const vps = {
    state: { current: '1.1.0', offer: null as object | null, checkedAt: at as number | null, error: null as string | null, run: null as object | null, isRunning: false,
      programs: { isConnected: true, version: '1.1.0', canUpdate: true, run: null as object | null } },
    sent: [] as [string, unknown][],
  }
  const offer = { version: '1.2.0', notes: 'Agent Pool is a part of the VPS now.\nBackups are faster.' }
  const on = (path: string, change: () => void) => page.route(`**/api/${path}`, route => {
    vps.sent.push([path, route.request().postDataJSON()])
    change()
    return route.fulfill({ json: vps.state })
  })
  await page.route('**/api/update', route => {
    if (route.request().method() === 'POST') {
      vps.sent.push(['update', route.request().postDataJSON()])
      vps.state = { ...vps.state, isRunning: true, run: { stage: 'installing', version: '1.2.0', from: '1.1.0', at } }
    }
    return route.fulfill({ json: vps.state })
  })
  await on('update/check', () => { if (vps.sent.length > 1) vps.state = { ...vps.state, offer } })
  await on('update/programs', () => { vps.state = { ...vps.state, programs: { ...vps.state.programs, run: { stage: 'installing', version: '1.2.0', from: '1.1.0', at: Date.now() } } } })
  await page.routeWebSocket('**/ws/live', ws => {
    ws.connectToServer().onMessage(text => ws.send(JSON.stringify({ ...JSON.parse(String(text)), newVersion: vps.state.offer ? '1.2.0' : '' })))
  })
  await page.reload()
  await expect(page.getByRole('heading', { name: 'Overview' })).toBeVisible()
  return vps
}

for (const name of Object.keys(LOOKS)) {
  test(`a new version is found, installed on the VPS, and then on the host computer, ${name}`, async ({ owner }) => {
    const check = await lookLike(owner, name, 'update')
    const vps = await serveVersions(owner)
    const main = owner.getByRole('main'), panel = main.getByRole('region', { name: 'Version' })
    await open(owner, 'settings')
    await expect(panel).toContainText('1.1.0, up to date')
    await expect(panel).not.toContainText(/key|GitHub/)
    await panel.getByRole('button', { name: 'Check for updates' }).click()
    await expect(owner.getByText('You have the newest version')).toBeVisible()
    await check('nothing-new')
    await panel.getByRole('button', { name: 'Check for updates' }).click()
    await expect(panel).toContainText('Backups are faster.')
    await check('found')

    // It is said where everybody looks, too.
    await open(owner, 'overview')
    await expect(main).toContainText('Version 1.2.0 is available')
    await check('overview')
    if (name !== 'phone') await expect(owner.getByRole('link', { name: 'Settings' }).getByRole('img', { name: 'Version 1.2.0 is available' })).toBeVisible()
    await main.getByRole('link', { name: 'See what is new' }).click()

    await panel.getByRole('button', { name: 'Update', exact: true }).click()
    await check('question')
    await owner.getByRole('dialog').getByRole('button', { name: 'Update' }).click()
    await expect(panel).toContainText('Updating to 1.2.0. Installing the new programs…')
    await check('running')

    const run = { stage: 'done', version: '1.2.0', from: '1.1.0', at: Date.now() }
    vps.state = { ...vps.state, current: '1.2.0', offer: null, isRunning: false, run }
    await expect(panel).toContainText('Updated from 1.1.0 to 1.2.0')
    await check('host-behind')
    await panel.getByRole('button', { name: 'Update host programs' }).click()
    await expect(panel).toContainText('The programs on the host computer are being updated')
    await check('host-running')
    vps.state = { ...vps.state, programs: { ...vps.state.programs, run: { ...run, stage: 'undone', error: 'The agent did not start' } } }
    await expect(panel).toContainText('so the old ones are back. The agent did not start.')
    await check('host-undone')
    vps.state = { ...vps.state, programs: { ...vps.state.programs, version: '1.2.0', run } }
    await expect(panel).toContainText('1.2.0, up to date', { timeout: 10_000 })
    // The installer on the host computer can be ahead of the VPS.
    vps.state = { ...vps.state, programs: { ...vps.state.programs, version: '1.3.0' } }
    await open(owner, 'overview')
    await open(owner, 'settings')
    await expect(panel).toContainText('1.3.0, newer than the VPS')
    await expect(panel.getByRole('button', { name: 'Update host programs' })).toHaveCount(0)
    await check('host-newer')
    expect(vps.sent).toEqual([['update/check', null], ['update/check', null], ['update', { version: '1.2.0' }], ['update/programs', null]])
  })
}
