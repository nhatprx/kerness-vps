import type { Page } from '@playwright/test'
import { act, download, expect, open, opensSocket, PAGES, PASSWORD, shot, signIn, statusOf, test } from './fixtures.ts'

test.beforeEach(({ vps }) => vps.incus.start('blog', 'secret', 'shop'))
test.afterEach(({ vps }) => vps.incus.stop())

const OWN = 'my very own password'

/** The owner adds a person and hands over the password and the key file. */
async function addPerson(owner: Page, name: string, rights: Record<string, string>) {
  await open(owner, 'people')
  await owner.getByRole('button', { name: 'Add person' }).click()
  await owner.getByLabel('Name').fill(name)
  // They only work on what is shared with them.
  await owner.getByLabel('Instances', { exact: true }).fill('0')
  await owner.getByLabel('Functions', { exact: true }).fill('0')
  for (const [project, right] of Object.entries(rights)) await owner.getByLabel(project, { exact: true }).selectOption(right)
  await shot(owner, `add-person-${name}`)
  await owner.getByRole('button', { name: 'Add', exact: true }).click()
  const handover = owner.getByRole('dialog', { name: `Temporary password of ${name}` })
  const password = (await handover.getByText(/^[A-Z2-7]{26}$/).textContent())!
  await handover.getByRole('button', { name: 'Next: key file' }).click()
  const key = await download(owner, `Download ${name}-first.conf`)
  await owner.getByRole('button', { name: 'Close' }).click()
  await expect(owner.getByRole('row', { name })).toContainText('Temporary password')
  return { password, key }
}

async function firstSignIn(page: Page, name: string, temporary: string) {
  await signIn(page, name, temporary)
  await expect(page.getByRole('heading', { name: 'Choose your password' })).toBeVisible()
  expect(await statusOf(page, 'GET', 'projects'), 'before choosing a password').toBe(403)
  await shot(page, 'choose-password')
  await page.getByLabel('Temporary password').fill(temporary)
  await page.getByLabel('New password', { exact: true }).fill(OWN)
  await page.getByLabel('New password again').fill(OWN)
  await page.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByRole('heading', { name: 'Instances' })).toBeVisible()
}

/** Everything that the pages of the owner ask for, and some of what they do. */
const OWNERS = [
  ...['people', 'snapshot', 'history?range=1h', 'events', 'devices', 'endpoint', 'dyndns', 'backups', 'storage', 'host', 'pool',
    'containers', 'services', 'processes', 'settings', 'update', 'cloudflare', 'stats?range=24h'].map(path => ['GET', path] as const),
  ['POST', 'people'], ['POST', 'devices'], ['DELETE', 'devices/first'], ['PUT', 'endpoint'], ['POST', 'projects'], ['PUT', 'projects/shop'],
  ['DELETE', 'projects/shop'], ['PUT', 'projects/shop/domains/example.com'], ['POST', 'projects/shop/snapshots'], ['PUT', 'settings'], ['POST', 'update'], ['POST', 'update/check'], ['POST', 'update/programs'],
  ['PUT', 'projects/shop/pool'], ['POST', 'sites'], ['PUT', 'sites/docs'], ['DELETE', 'sites/docs'], ['POST', 'sites/docs/deploy'], ['POST', 'sites/docs/open'],
  ...['sign-in', 'finish', 'token', 'repair', 'disconnect'].map(path => ['POST', `cloudflare/${path}`] as const), ['PUT', 'cloudflare/client'],
  ...['on', 'off', 'erase', 'keys', 'open'].map(path => ['POST', `pool/${path}`] as const),
  ['PUT', 'pool/domains/pool.example.com'], ['DELETE', 'pool/domains/pool.example.com'], ['DELETE', 'backups/folders/pool/copies'],
] as const

/** What somebody who is not the owner gets when their browser asks for more than the pages offer. */
async function expectOnlySharedThings(page: Page) {
  await expect(page.getByRole('navigation', { name: 'Main navigation' }).getByRole('link')).toHaveText(['Instances', 'Keys for agents', 'Cloudflare', 'GitHub'])
  // Also at the addresses of the two lists that there were before.
  for (const id of [...Object.keys(PAGES), 'pool', 'projects', 'sites']) {
    await page.evaluate(id => { location.hash = id }, id)
    await expect(page.getByRole('heading', { level: 1 })).toHaveText(id === 'keys' || id === 'cloudflare' ? PAGES[id] : 'Instances')
  }
  await page.evaluate(() => { location.hash = 'instances' })
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('Instances')
  for (const [method, path] of OWNERS) {
    expect(await statusOf(page, method, path), `${method} ${path}`).toBe(403)
  }
  for (const path of ['live', 'terminal', 'projects/secret/terminal']) expect(await opensSocket(page, path), path).toBe(false)
  expect(await statusOf(page, 'POST', 'projects/secret/state', { verb: 'stop' })).toBe(403)
}

/** What a browser reports when it asks for a socket that is not for it, and when the person is disabled. */
const REFUSED = /WebSocket connection to .* failed|^GET \/: 403$/

test('somebody with View sees an instance and can do nothing to it', async ({ owner, openWith }) => {
  const { password, key } = await addPerson(owner, 'vera', { shop: 'view' })
  const page = await openWith(key, REFUSED)
  // Their device never opens the account of the owner.
  await signIn(page, 'owner', PASSWORD)
  await expect(page.getByRole('alert')).toHaveText('Wrong name or password')
  await firstSignIn(page, 'vera', password)

  const row = page.getByRole('row', { name: 'shop' })
  await expect(row).toContainText('Running')
  await page.getByRole('button', { name: 'Actions for shop' }).click()
  await expect(page.locator('[popover]:popover-open').getByRole('button')).toHaveText(['Statistics'])
  await page.keyboard.press('Escape')
  await expect(page.getByText(/blog|secret/)).toHaveCount(0)
  await shot(page, 'member-view')
  await row.getByRole('link', { name: 'shop' }).click()
  await expect(page.getByRole('navigation', { name: 'Parts of shop' }).getByRole('link')).toHaveText(['Overview', 'Statistics'])
  await expect(page.getByRole('main')).toContainText('10.20.30.2')
  await expectOnlySharedThings(page)
  expect(await statusOf(page, 'POST', 'projects/shop/state', { verb: 'stop' })).toBe(403)
  expect(await opensSocket(page, 'projects/shop/terminal')).toBe(false)

  await expect(owner.getByRole('row', { name: 'vera' })).toContainText('Active')
  // The owner takes the instance away, and it leaves the page of vera by itself.
  await act(owner, 'vera', 'Permissions')
  await owner.getByLabel('shop').selectOption('')
  await owner.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByText('No instance is shared with you yet')).toBeVisible()
})

test('somebody with Manage runs their instance, until they are disabled', async ({ owner, openWith }) => {
  const { password, key } = await addPerson(owner, 'mark', { shop: 'manage', blog: 'view' })
  const page = await openWith(key, REFUSED)
  await firstSignIn(page, 'mark', password)
  await expect(page.getByRole('row', { name: 'blog' })).toBeVisible()
  await expect(page.getByText('secret')).toHaveCount(0)
  await expectOnlySharedThings(page)

  await page.getByRole('button', { name: 'Actions for shop' }).click()
  await expect(page.locator('[popover]:popover-open').getByRole('button')).toHaveText(['Terminal', 'Upload files', 'Statistics', 'Restart', 'Stop'])
  await shot(page, 'member-manage')
  await page.keyboard.press('Escape')
  // Their app has what equals a terminal, so blog, which they only see, says no.
  await page.getByRole('row', { name: 'shop' }).getByRole('link', { name: 'shop' }).click()
  await expect(page.getByRole('link', { name: 'Connect a repository' })).toBeVisible()
  await shot(page, 'member-app')
  expect(await statusOf(page, 'GET', 'projects/shop/app')).toBe(200)
  expect(await statusOf(page, 'GET', 'projects/blog/app')).toBe(403)
  await open(page, 'instances')
  await act(page, 'shop', 'Stop')
  await page.getByRole('dialog').getByRole('button', { name: 'Stop' }).click()
  await expect(page.getByRole('row', { name: 'shop' })).toContainText('Stopped')
  await act(page, 'shop', 'Start')
  await expect(page.getByRole('row', { name: 'shop' })).toContainText('Running')

  await act(page, 'shop', 'Terminal')
  await expect(page.locator('.xterm-rows')).toContainText('shop#')
  await page.keyboard.type('echo $((6*7))-works\n')
  await expect(page.locator('.xterm-rows')).toContainText('42-works')
  await shot(page, 'member-terminal')

  await act(owner, 'mark', 'Disable')
  await owner.getByRole('dialog').getByRole('button', { name: 'Disable' }).click()
  await expect(owner.getByRole('row', { name: 'mark' })).toContainText('Disabled')
  await expect(page.getByText('Session closed')).toBeVisible()
  expect(await statusOf(page, 'GET', 'projects')).toBe(403)
  await expect(page.getByRole('alert')).toHaveText('This device is not allowed')
  await shot(page, 'member-disabled')

  // Enabled again they can come back on the page that is still open, but only with their password.
  await act(owner, 'mark', 'Enable')
  await expect(owner.getByRole('row', { name: 'mark' })).toContainText('Active')
  await expect(page.getByLabel('Name')).toBeVisible()
  await signIn(page, 'mark', OWN)
  await expect(page.getByRole('heading', { name: 'Inside shop' })).toBeVisible()
})
