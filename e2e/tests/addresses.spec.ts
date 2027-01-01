import type { Browser, Page } from '@playwright/test'
import { createHmac } from 'node:crypto'
import { installTunnel } from './cloudflare.ts'
import { act, expect, keyOf, open, PASSWORD, shot, signIn, signInAgain, statusOf, test } from './fixtures.ts'

// The whole way with the real answers of the VPS: a new one gets its addresses, and then the owner and a developer use them.
test.use({ ownVps: 'addresses' })

const OWNER = 'https://vps.example.com', DEV = 'https://dev.example.com'
const ELSEWHERE = '198.51.100.9', OWN = 'my very own password'

/** What the app on the phone shows. Each code works once, so the next sign-in takes that of a later step. */
function codeOf(secret: string, later = 0) {
  const letters = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567'
  const bits = [...secret].map(letter => letters.indexOf(letter).toString(2).padStart(5, '0')).join('')
  const key = Buffer.from(bits.match(/.{8}/g)!.map(byte => parseInt(byte, 2)))
  const step = Buffer.alloc(8)
  step.writeBigUInt64BE(BigInt(Math.floor(Date.now() / 30_000) + later))
  const mac = createHmac('sha1', key).update(step).digest(), at = mac.at(-1)! & 15
  return String((mac.readUInt32BE(at) & 0x7fffffff) % 1_000_000).padStart(6, '0')
}

/** An unknown browser only shows a code. The owner compares it where they are signed in, and the other page goes on by itself. */
async function approve(owner: Page, other: Page, name: string, picture = '') {
  const code = (await other.getByText(/^[A-Z2-9]{3}-[A-Z2-9]{3}$/).textContent())!
  await expect(other.getByLabel('Password')).toHaveCount(0)
  expect(await statusOf(other, 'GET', 'me')).toBe(401)
  if (picture) await shot(other, `${picture}-waits`)
  await open(owner, 'devices')
  await owner.getByRole('button', { name: `Approve ${code}` }).click()
  const ask = owner.getByRole('dialog', { name: 'Approve this browser?' })
  await expect(ask).toContainText(code)
  await expect(ask.getByRole('button', { name: 'Approve' })).toBeDisabled()
  await ask.getByRole('checkbox').check()
  await ask.getByLabel('Name').fill(name)
  if (picture) await shot(owner, `${picture}-asks`)
  await ask.getByRole('button', { name: 'Approve' }).click()
  await expect(owner.getByRole('list', { name: 'Approved browsers' })).toContainText(name)
  await expect(other.getByLabel('Password')).toBeVisible()
}

const visit = async (browser: Browser, address: string) => {
  const page = await (await browser.newContext({ baseURL: address, ignoreHTTPSErrors: true })).newPage()
  return { page, status: (await page.goto('/'))!.status() }
}

test('a new VPS gets its addresses, and they open for the right people only', async ({ page, browser, vps }) => {
  const tunnel = installTunnel()
  await vps.incus.start('shop')
  let secret = '', recovery = ''
  const readSecret = async (from: typeof page) => (await from.getByText(/^([A-Z2-7]{4} ){7}[A-Z2-7]{4}$/).textContent())!.replaceAll(' ', '')
  await page.goto('/')
  await signInAgain(page)

  await test.step('the first run', async () => {
    await page.getByLabel('API token').fill(await vps.cloudflare.makeToken())
    await page.keyboard.press('Enter')
    const domain = page.getByRole('textbox', { name: 'Your domain' })
    await domain.fill('not-mine.example')
    await page.getByRole('button', { name: 'Use this domain' }).click()
    await expect(page.getByRole('alert')).toContainText('does not have not-mine.example. It has: example.com')
    await domain.fill('example.com')
    await page.getByRole('button', { name: 'Use this domain' }).click()
    await page.getByLabel('Your password').fill(PASSWORD)
    await page.keyboard.press('Enter')
    secret = await readSecret(page)
    expect((await visit(browser, OWNER)).status, 'before the second step').toBe(403)
    await page.getByLabel('Code from the app').fill(codeOf(secret))
    await page.keyboard.press('Enter')
    recovery = (await page.getByText(/^([A-Z2-7]{4}-){3}[A-Z2-7]{4}$/).first().textContent())!
    await page.getByLabel('I have saved them').check()
    await page.getByRole('button', { name: 'Next' }).click()
    await expect(page.getByText('203.0.113.5')).toBeVisible()
    expect((await visit(browser, OWNER)).status, 'before an address is allowed').toBe(403)
    await page.getByRole('button', { name: 'Allow this network' }).click()
    await expect(page.getByRole('link', { name: 'vps.example.com' })).toBeVisible()
    await shot(page, 'real-first-run-done')
    await page.getByRole('button', { name: 'Open the dashboard' }).click()
    await expect(page.getByRole('heading', { name: 'Overview' })).toBeVisible()
    expect((await vps.cloudflare.state()).records.map(({ name }) => name).sort()).toEqual(['dev.example.com', 'vps.example.com'])
    expect(tunnel.actions(), 'the tunnel starts').toContain('restart vps-control-web.service')
  })

  const home = (await visit(browser, OWNER)).page
  await test.step('the owner, at an allowed address', async () => {
    await approve(page, home, 'My laptop', 'real-browser')
    await signInAgain(home)
    await home.getByLabel('Code from the app').fill('000000')
    await home.keyboard.press('Enter')
    await expect(home.getByRole('alert')).toHaveText('Wrong code')
    await home.getByLabel('Code from the app').fill(codeOf(secret, 1))
    await home.keyboard.press('Enter')
    await expect(home.getByRole('heading', { name: 'Overview' })).toBeVisible()
    await open(home, 'cloudflare')
    await expect(home.getByText('You are here')).toBeVisible()
    await shot(home, 'real-owner-at-the-door')
  })

  await test.step('a browser that is removed is signed out, and has to ask again', async () => {
    const { page: lost } = await visit(browser, OWNER)
    await approve(page, lost, 'Lost phone')
    await page.getByRole('button', { name: 'Remove Lost phone' }).click()
    await page.getByRole('dialog').getByRole('button', { name: 'Remove' }).click()
    await expect(page.getByRole('dialog')).toHaveCount(0)
    expect(await statusOf(lost, 'GET', 'me')).toBe(401)
    await lost.goto('/')
    await expect(lost.getByLabel('Password')).toHaveCount(0)
    await expect(lost.getByText(/^[A-Z2-9]{3}-[A-Z2-9]{3}$/)).toBeVisible()
    // The one of the owner is another one, and still signed in.
    expect(await statusOf(home, 'GET', 'me')).toBe(200)
  })

  await test.step('others who keep asking do not keep the owner out', async () => {
    let mine: Page
    for (let n = 0; ; n++) {
      mine = (await visit(browser, OWNER)).page
      const title = mine.getByRole('heading')
      await expect(title).toBeVisible()
      if (await title.textContent() === 'Too many devices are waiting') break
      expect(n).toBeLessThan(5)
    }
    const word = mine.getByLabel('Word from Devices')
    await word.fill('AAAA-AAAA')
    await mine.getByRole('button', { name: 'Ask again' }).click()
    await expect(mine.getByText('This word is not right')).toBeVisible()
    await shot(mine, 'real-browser-full')
    await open(page, 'devices')
    await page.getByRole('button', { name: 'Reserve a place' }).click()
    await word.fill((await page.getByText(/^[A-Z2-7]{4}-[A-Z2-7]{4}$/).textContent())!)
    await shot(page, 'real-reserved-place')
    await mine.getByRole('button', { name: 'Ask again' }).click()
    await approve(page, mine, 'Mine')
    const refuse = page.getByRole('button', { name: /^Refuse / })
    while (await refuse.count() > 0) {
      const before = await refuse.count()
      await refuse.first().click()
      await expect(refuse).toHaveCount(before - 1)
    }
  })

  await test.step('the owner, anywhere else', async () => {
    await vps.cloudflare.comeFrom(ELSEWHERE)
    expect(await statusOf(home, 'GET', 'me'), 'the session does not move').toBe(403)
    const other = await visit(browser, OWNER)
    expect(other.status).toBe(403)
    expect(await other.page.locator('body').textContent()).toBe('')
    const { page: dev, status } = await visit(browser, DEV)
    expect(status).toBe(200)
    await signIn(dev, 'owner', PASSWORD)
    await expect(dev.getByRole('alert')).toHaveText('Wrong name or password')
  })

  let temporary = ''
  await test.step('the owner adds a developer', async () => {
    await open(page, 'people')
    await page.getByRole('button', { name: 'Add person' }).click()
    await page.getByLabel('Name').fill('dana')
    await page.getByRole('button', { name: 'Add', exact: true }).click()
    const handover = page.getByRole('dialog', { name: 'Temporary password of dana' })
    temporary = (await handover.getByText(/^[A-Z2-7]{26}$/).textContent())!
    await page.keyboard.press('Escape')
    const people = await page.evaluate(async key => (await fetch('/api/people', { headers: { 'x-vps-key': key } })).json(), await keyOf(page))
    const { id } = (people.people ?? people).find(({ name }: { name: string }) => name === 'dana')
    expect(await statusOf(page, 'PUT', `people/${id}/limits`, { projects: 2, cpu: 2, memoryGB: 2, diskGB: 20 })).toBe(200)
  })

  await test.step('the developer signs in from anywhere and sees nothing of the owner', async () => {
    const { page: dev } = await visit(browser, DEV)
    await signIn(dev, 'dana', temporary)
    const own = await readSecret(dev)
    await dev.getByLabel('Code from the app').fill(codeOf(own))
    await dev.keyboard.press('Enter')
    await dev.getByLabel('I have saved them').check()
    await dev.getByRole('button', { name: 'Open the dashboard' }).click()
    await dev.getByLabel('Temporary password').fill(temporary)
    await dev.getByLabel('New password', { exact: true }).fill(OWN)
    await dev.getByLabel('New password again').fill(OWN)
    await dev.getByRole('button', { name: 'Save' }).click()
    await expect(dev.getByRole('heading', { name: 'Instances' })).toBeVisible()
    await expect(dev.getByLabel('What you may use')).toContainText('0 / 2')
    await expect(dev.getByRole('row', { name: 'shop' })).toHaveCount(0)
    expect(await statusOf(dev, 'GET', 'sites')).toBe(200)
    for (const path of ['people', 'addresses', 'cloudflare', 'settings', 'snapshot', 'devices']) expect(await statusOf(dev, 'GET', path), path).toBe(403)
    expect(await statusOf(dev, 'DELETE', 'projects/shop')).toBe(403)
    await shot(dev, 'real-developer')
    // The account of a developer is worth nothing at the door of the owner, also at an allowed address.
    await vps.cloudflare.comeFrom('203.0.113.5')
    const { page: wrong } = await visit(browser, OWNER)
    await approve(page, wrong, 'Somebody else')
    await wrong.getByLabel('Password').fill(OWN)
    await wrong.getByRole('button', { name: 'Sign in' }).click()
    await expect(wrong.getByRole('alert')).toBeVisible()
  })

  await test.step('an instance becomes public', async () => {
    await open(page, 'instances')
    await act(page, 'shop', 'Publish')
    await page.getByLabel('Port').fill('3000')
    await page.keyboard.press('Enter')
    // There are no DNS servers here, so the VPS never finds out that it works.
    await expect(page.getByText(/^Creating the address\. This usually/)).toBeVisible()
    await expect(page.getByRole('link', { name: 'shop.example.com' })).toHaveCount(0)
    expect((await vps.cloudflare.state()).records.map(({ name }) => name)).toContain('shop.example.com')
    await page.keyboard.press('Escape')
  })

  await test.step('a recovery code works once, and removing the domain closes everything', async () => {
    const again = (await visit(browser, OWNER)).page
    await approve(page, again, 'A phone')
    for (const isFirst of [true, false]) {
      // Signs out, and stays the same browser.
      await again.context().clearCookies({ name: /^(?!__Host-vps_browser)/ })
      await again.goto('/')
      await signInAgain(again)
      await again.getByRole('button', { name: 'No phone? Use a recovery code' }).click()
      await again.getByLabel('Recovery code').fill(recovery)
      await again.keyboard.press('Enter')
      if (isFirst) await expect(again.getByRole('heading', { name: 'Overview' })).toBeVisible()
      else await expect(again.getByRole('alert')).toHaveText('Wrong code')
    }
    // Without its data, a browser is a new one.
    await again.context().clearCookies()
    await again.goto('/')
    await expect(again.getByText(/^[A-Z2-9]{3}-[A-Z2-9]{3}$/)).toBeVisible()
    await expect(again.getByLabel('Password')).toHaveCount(0)
    expect(await statusOf(page, 'DELETE', 'addresses/base')).toBe(200)
    expect((await vps.cloudflare.state()).records).toEqual([])
    expect((await visit(browser, OWNER)).status).toBe(403)
    expect((await visit(browser, DEV)).status).toBe(403)
  })
  tunnel.remove()
  await vps.incus.stop()
})
