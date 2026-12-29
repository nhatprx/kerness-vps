import type { Page } from '@playwright/test'
import { act, expect, lookLike, LOOKS, open, test } from './fixtures.ts'

// There is no systemd in the container and so no Agent Pool. The browser gets the answers of a VPS that has it.
type State = { condition: string; proxy: boolean; accounts: number; domain: string }
const OFF: State = { condition: 'off', proxy: false, accounts: 0, domain: '' }

async function servePool(page: Page, first: State) {
  const vps = { state: first, sent: [] as [string, unknown][], passes: 0 }
  const on = (path: string, answer: (body: any) => object) => page.route(`**/api/${path}`, route => {
    const body = route.request().postDataJSON() as unknown
    vps.sent.push([`${route.request().method()} ${path}`, body])
    return route.fulfill({ json: answer(body) })
  })
  const become = (state: Partial<State>) => { vps.state = { ...vps.state, ...state }; return { ok: true } }
  await page.route('**/api/pool', route => route.fulfill({ json: vps.state }))
  await on('pool/on', () => become({ condition: 'running' }))
  await on('pool/off', () => become({ condition: 'off' }))
  await on('pool/erase', () => become(OFF))
  await on('pool/keys', () => ({ key: 'apd-0123456789abcdefghijklmnopqrstuv' }))
  await on('pool/domains/pool.example.com', () => become({ domain: vps.state.domain ? '' : 'pool.example.com' }))
  await page.route('**/api/pool/open', route => route.fulfill({ json: { url: `http://localhost:8788/?pass=${++vps.passes}` } }))
  // Each pass opens the page once, as on the VPS.
  const used = new Set<string>()
  await page.context().route('http://localhost:8788/**', route => {
    const pass = new URL(route.request().url()).searchParams.get('pass')
    const isNew = !!pass && !used.has(pass)
    if (pass) used.add(pass)
    return route.fulfill({ contentType: 'text/html', body: isNew ? `<h1>Accounts, pass ${pass}</h1>` : 'Open Agent Pool from the dashboard' })
  })
  await page.route('**/api/cloudflare', route => route.fulfill({ json: {
    kind: 'oauth', canSignIn: true, ownClient: '', since: 1, error: null, zones: [{ name: 'example.com', account: 'Home', status: 'active' }], tokenPage: '', userTokenPage: '',
  } }))
  // The menu has asked before, and got the answer of the container.
  await page.reload()
  await expect(page.getByRole('heading', { name: 'Overview' })).toBeVisible()
  return vps
}

test('a VPS without Agent Pool does not show it in the menu', async ({ owner }) => {
  await expect(owner.getByRole('link', { name: 'Services' })).toBeVisible()
  await expect(owner.getByRole('link', { name: 'Agent Pool' })).toHaveCount(0)
  await open(owner, 'pool')
  await expect(owner.getByRole('main')).toContainText('comes without Agent Pool')
})

for (const name of Object.keys(LOOKS)) {
  test(`Agent Pool from turning it on to deleting it, ${name}`, async ({ owner }) => {
    const check = await lookLike(owner, name, 'pool')
    const vps = await servePool(owner, { ...OFF, condition: 'incomplete' })
    await open(owner, 'pool')
    const main = owner.getByRole('main'), ask = owner.getByRole('dialog')
    await expect(main).toContainText('Agent Pool is not complete')
    await expect(main.getByRole('button', { name: 'Turn on' })).toHaveCount(0)
    await check('incomplete')

    vps.state = OFF
    await expect(main).toContainText('Only for the accounts and devices of one person')
    await check('off')
    await main.getByRole('button', { name: 'Turn on' }).click()
    await expect(main).toContainText('There is no account yet')
    await expect(owner.frameLocator('iframe[title="Agent Pool"]').getByRole('heading')).toHaveText('Accounts, pass 1')
    vps.state = { ...vps.state, accounts: 3, proxy: true }
    await expect(main).toContainText('3 accounts, ready for your devices')
    await check('running')

    const [tab] = await Promise.all([owner.waitForEvent('popup'), main.getByRole('button', { name: 'Open in a new tab' }).click()])
    await expect(tab.getByRole('heading')).toHaveText('Accounts, pass 2')
    expect(await tab.evaluate(() => window.opener)).toBeNull()
    await tab.close()

    await main.getByRole('button', { name: 'Share' }).click()
    await check('share')
    await ask.getByLabel('Domain').fill('pool.example.com')
    await ask.getByRole('button', { name: 'Set' }).click()
    await expect(ask).toContainText('https://pool.example.com')
    await check('share-domain')
    await ask.getByRole('button', { name: 'Add device' }).click()
    await ask.getByLabel('Device name').fill('MacBook')
    await ask.getByLabel('Limit per week, USD').fill('12.5')
    await check('add-device')
    await ask.getByRole('button', { name: 'Add', exact: true }).click()
    await expect(ask.getByLabel('Settings to copy')).toContainText('apd-0123456789')
    await ask.getByLabel('Where the device is').selectOption('Any other device')
    await ask.getByRole('button', { name: 'Codex' }).click()
    await expect(ask.getByLabel('Settings to copy')).toContainText('base_url = "https://pool.example.com/backend-api/codex"')
    await check('key')
    await ask.getByRole('button', { name: 'Close' }).click()
    await expect(owner.locator('body')).not.toContainText('apd-0123456789')

    vps.state = { ...vps.state, condition: 'failed' }
    await expect(main).toContainText('Agent Pool does not start')
    await expect(main.locator('iframe')).toHaveCount(0)
    await check('failed')
    await main.getByRole('button', { name: 'Turn off' }).click()
    await expect(main).toContainText('pool.example.com still leads to Agent Pool')
    await check('off-with-domain')
    await main.getByRole('button', { name: 'More for Agent Pool' }).click()
    await main.getByRole('button', { name: 'Delete everything' }).click()
    await expect(ask.getByRole('button', { name: 'Delete' })).toBeDisabled()
    await ask.getByLabel('Type "delete" to confirm').fill('delete')
    await check('delete')
    await ask.getByRole('button', { name: 'Delete' }).click()
    await expect(ask).toHaveCount(0)
    await expect(main).not.toContainText('pool.example.com')
    expect(vps.sent).toEqual([
      ['POST pool/on', null], ['PUT pool/domains/pool.example.com', { takeOver: false }], ['POST pool/keys', { name: 'MacBook', weeklyUsd: 12.5 }],
      ['POST pool/off', null], ['POST pool/erase', { confirm: 'delete' }],
    ])
  })
}

test('a project gets a key of its own for Agent Pool', async ({ owner, vps }) => {
  await vps.incus.start('shop')
  await servePool(owner, { condition: 'running', proxy: true, accounts: 1, domain: '' })
  let uses = false
  await owner.route('**/api/projects', async route => {
    const response = await route.fetch(), list = await response.json() as { projects: object[] }
    return route.fulfill({ response, json: { ...list, projects: list.projects.map(project => ({ ...project, pool: uses })) } })
  })
  await owner.route('**/api/projects/shop/pool', route => {
    uses = (route.request().postDataJSON() as { on: boolean }).on
    return route.fulfill({ json: uses ? { key: 'apd-of-the-project' } : { ok: true } })
  })
  const check = await lookLike(owner, 'phone', 'pool')
  await open(owner, 'projects')
  await act(owner, 'shop', 'Use Agent Pool')
  await check('project')
  await owner.getByRole('dialog').getByRole('button', { name: 'Use it' }).click()
  const key = owner.getByRole('dialog', { name: 'Key for shop' })
  await expect(key.getByLabel('Settings to copy')).toContainText('http://localhost:3466')
  await check('project-key')
  await key.getByRole('button', { name: 'Close' }).click()
  await expect(owner.getByRole('row', { name: 'shop' })).toContainText('uses Agent Pool')
  await act(owner, 'shop', 'Stop using Agent Pool')
  await owner.getByRole('dialog').getByRole('button', { name: 'Stop using it' }).click()
  await expect(owner.getByRole('row', { name: 'shop' })).not.toContainText('uses Agent Pool')
  await vps.incus.stop()
})
