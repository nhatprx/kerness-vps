import type { Page } from '@playwright/test'
import { expect, lookLike, LOOKS, open, sticksOut, test } from './fixtures.ts'

// The own addresses of the VPS need the internet, so the browser gets the answers of a VPS that has them.

const DOORS = [{ kind: 'owner', label: 'vps', name: 'vps.example.com' }, { kind: 'dev', label: 'dev', name: 'dev.example.com' }].map(door => ({ ...door, isOn: true, state: 'ready', error: null }))
const NEW = { base: '', here: '203.0.113.5', secondStep: false, zones: ['example.com', 'a-domain-with-a-very-long-name-indeed.example'], isNew: true, allowed: [] as object[],
  doors: DOORS.map(door => ({ ...door, name: '', isOn: false, state: 'off' })) }
const HOME = { id: 'a1', name: 'Home', range: '203.0.113.5', lastUsed: Date.UTC(2026, 11, 30, 9), isHere: true, isCurrent: false }
const READY = { ...NEW, base: 'example.com', doors: DOORS, secondStep: true, isNew: false, allowed: [HOME, { ...HOME, id: 'a2', name: 'An office with a rather long name', range: '2001:db8:1234:5678::/64', lastUsed: null, isHere: false }] }
const CLOUDFLARE = { kind: 'token', canSignIn: false, ownClient: '', since: Date.UTC(2026, 11, 30, 9), error: null, zones: NEW.zones.map(name => ({ name, account: 'Home', status: 'active' })),
  tokenPage: 'https://dash.cloudflare.com/?to=/:account/api-tokens', userTokenPage: 'https://dash.cloudflare.com/profile/api-tokens' }
const SECRET = { secret: 'JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP', uri: 'otpauth://totp/VPS%20Control:dana?secret=JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP&issuer=VPS%20Control' }
const RECOVERY = Array.from({ length: 10 }, (_, i) => `K7WQ-${2222 + i}-X2MZ-Q5RT`)

/** Answers by method and path, all others go to the VPS. They may change while the page is open. */
async function answer(page: Page, answers: Record<string, () => { status?: number; json: unknown }>) {
  await page.route('**/api/**', route => {
    const one = answers[`${route.request().method()} ${new URL(route.request().url()).pathname.replace('/api', '')}`]
    return one ? route.fulfill(one()) : route.fallback()
  })
}

for (const look of Object.keys(LOOKS)) {
  test(`the first run, with the keyboard, ${look}`, async ({ owner }) => {
    const check = await lookLike(owner, look, 'first-run')
    let own = NEW, account: object = { ...CLOUDFLARE, kind: '', since: 0, zones: [] }
    await answer(owner, {
      'GET /addresses': () => ({ json: own }), 'GET /cloudflare': () => ({ json: account }),
      'POST /cloudflare/token': () => ({ json: account = CLOUDFLARE }),
      'PUT /addresses/base': () => { own = { ...own, base: 'example.com', doors: DOORS }; return { json: { ok: true } } },
      'POST /second-step/begin': () => ({ json: SECRET }),
      'POST /second-step/confirm': () => { own = { ...own, secondStep: true }; return { json: { recovery: RECOVERY } } },
      'POST /addresses/allowed': () => { own = { ...own, allowed: [HOME] }; return { json: { ok: true } } },
      'POST /addresses/seen': () => { own = { ...own, isNew: false }; return { json: { ok: true } } },
    })
    await owner.reload()
    const step = (name: string) => expect(owner.getByRole('region', { name })).toBeVisible()
    await step('Connect Cloudflare')
    await check('1-cloudflare')
    await owner.getByLabel('API token').fill('cfat_1')
    await owner.keyboard.press('Enter')
    await step('Your domain')
    await owner.getByRole('textbox', { name: 'Your domain' }).fill('example.com')
    const [frame, zone] = await Promise.all([owner.getByRole('region', { name: 'Your domain' }), owner.getByRole('button', { name: NEW.zones[1]! })].map(one => one.boundingBox()))
    expect(zone!.x + zone!.width).toBeLessThan(frame!.x + frame!.width)
    await check('2-domain')
    await owner.keyboard.press('Enter')
    await step('Authenticator app')
    await owner.getByLabel('Your password').fill('my password')
    await owner.keyboard.press('Enter')
    await expect(owner.getByRole('img', { name: /^QR code/ })).toBeVisible()
    await check('3-app')
    await owner.getByLabel('Code from the app').fill('123456')
    await owner.keyboard.press('Enter')
    await step('Recovery codes')
    await expect(owner.getByRole('button', { name: 'Next' })).toBeDisabled()
    await owner.getByLabel('I have saved them').press('Space')
    await check('4-codes')
    await owner.getByRole('button', { name: 'Next' }).press('Enter')
    await step('Allow your network')
    await check('5-network')
    await owner.getByRole('button', { name: 'Allow this network' }).press('Enter')
    await step('Your VPS has an address')
    await expect(owner.getByRole('link', { name: 'vps.example.com' })).toHaveAttribute('href', 'https://vps.example.com')
    await expect(owner.getByRole('link', { name: 'dev.example.com' })).toHaveAttribute('href', 'https://dev.example.com')
    await check('6-done')
    await owner.getByRole('button', { name: 'Open the dashboard' }).press('Enter')
    await expect(owner.getByRole('heading', { name: 'Overview' })).toBeVisible()
    // It does not come back.
    await owner.reload()
    await expect(owner.getByRole('heading', { name: 'Overview' })).toBeVisible()
  })

  test(`the addresses on the page Cloudflare, ${look}`, async ({ owner }) => {
    const check = await lookLike(owner, look, 'addresses')
    await answer(owner, { 'GET /addresses': () => ({ json: READY }), 'GET /cloudflare': () => ({ json: CLOUDFLARE }), 'GET /second-step': () => ({ json: { isOn: true, left: 9 } }) })
    await open(owner, 'cloudflare')
    await expect(owner.getByRole('switch', { name: 'vps.example.com is open' })).toBeChecked()
    await check('page')
    const forms: [button: string, form: string][] = [['Change names', 'Change names'], ['Change', 'Second step'], ['Allow another address', 'Allow another address'], ['Remove Home', 'Remove Home?'], ['Remove', 'Remove the main domain example.com?']]
    for (const [button, name] of forms) {
      await owner.getByRole('main').getByRole('button', { name: button, exact: true }).click()
      await expect(owner.getByRole('dialog', { name })).toBeVisible()
      await check(name.toLowerCase().replaceAll(/[^a-z]+/g, '-'))
      await owner.keyboard.press('Escape')
      await expect(owner.getByRole('dialog')).toHaveCount(0)
    }
  })

  test(`signing in with a code, ${look}`, async ({ page }) => {
    const check = await lookLike(page, look, 'code')
    let next = 'code'
    await answer(page, {
      'GET /login': () => ({ json: { asksName: true, door: 'dev' } }), 'POST /login': () => ({ json: { next, ticket: 'T1' } }), 'POST /login/setup': () => ({ json: SECRET }),
      'POST /login/code': () => (next === 'code' ? { status: 401, json: { error: 'Wrong code' } } : { json: { key: 'made-up', recovery: RECOVERY } }),
    })
    await page.goto('/')
    const signIn = async () => {
      await page.getByLabel('Name').fill('dana')
      await page.getByLabel('Password').fill('my password')
      await page.keyboard.press('Enter')
    }
    await signIn()
    await expect(page.getByLabel('Code from the app')).toBeFocused()
    await page.keyboard.type('123 456')
    await page.keyboard.press('Enter')
    await expect(page.getByRole('alert')).toHaveText('Wrong code')
    await check('app')
    await page.getByRole('button', { name: 'No phone? Use a recovery code' }).click()
    await expect(page.getByLabel('Recovery code')).toBeFocused()
    await check('recovery')
    await page.getByRole('button', { name: 'Back to the password' }).click()
    next = 'setup'
    await signIn()
    await expect(page.getByRole('img', { name: /^QR code/ })).toBeVisible()
    await check('setup')
    await page.getByLabel('Code from the app').fill('123456')
    await page.keyboard.press('Enter')
    await expect(page.getByText(RECOVERY[9]!)).toBeVisible()
    await expect(page.getByRole('button', { name: 'Open the dashboard' })).toBeDisabled()
    await check('recovery-codes')
  })

  test(`what a developer sees, ${look}`, async ({ owner }) => {
    const check = await lookLike(owner, look, 'developer')
    const project = { state: 'running', busy: null, image: 'ubuntu/26.04', ip: '10.20.30.2', createdAt: 0, usage: { cpu: 7, memory: 5e8, disk: 4e9 }, storage: false, pool: false, canPublish: true, isPublic: false, publicPorts: [] }
    const limits = { cpu: 1, memoryGB: 1, diskGB: 10 }
    let ports: object[] = []
    await answer(owner, {
      'GET /me': () => ({ json: { name: 'dana', isOwner: false, mustChoosePassword: false, rights: { shop: 'manage' }, door: 'dev', secondStep: true, limits: { projects: 3, cpu: 4, memoryGB: 4, diskGB: 60 }, used: null } }),
      'GET /domains': () => ({ json: { domains: [], connected: true, error: null } }),
      'GET /sites': () => ({ json: [] }), 'GET /health': () => ({ json: [] }), 'GET /own-domains': () => ({ json: [] }),
      'GET /projects': () => ({ json: { capacity: { cpu: 0, memoryGB: 0, memoryNowGB: 0, diskGB: 0, diskFreeGB: 0 }, images: [{ id: 'ubuntu/26.04', label: 'Ubuntu 26.04' }], projects: [
        { ...project, name: 'api', owner: 'dana', limits, address: 'api.example.com', isPublic: ports.length > 0, publicPorts: ports },
        { ...project, name: 'shop', owner: '', limits, address: 'shop.example.com' },
      ] } }),
      'PUT /projects/api/public/3000': () => { ports = [{ port: 3000, address: 'api.example.com', progress: { state: 'creating' } }]; return { json: { address: 'api.example.com' } } },
    })
    await owner.reload()
    await expect(owner.getByLabel('What you may use')).toContainText('1 / 3')
    await expect(owner.getByRole('row', { name: 'api' })).toContainText('Private')
    if (look === 'phone') await owner.getByRole('button', { name: 'Open menu' }).click()
    await expect(owner.getByRole('navigation', { name: 'Main navigation' }).getByRole('link')).toHaveText(['Instances', 'Keys for agents', 'Cloudflare', 'GitHub'])
    if (look === 'phone') await owner.keyboard.press('Escape')
    await check('instances')
    await owner.getByRole('button', { name: 'New instance' }).click()
    await owner.getByRole('radio', { name: 'Empty machine' }).check()
    await check('create')
    await open(owner, 'instances')
    await owner.getByRole('button', { name: 'Actions for api' }).click()
    await expect(owner.locator('[popover]:popover-open').getByRole('button')).toHaveText(['Terminal', 'Upload files', 'Statistics', 'Publish', 'Change resources', 'Domains', 'Restart', 'Stop', 'Delete'])
    await owner.getByRole('button', { name: 'Publish', exact: true }).click()
    const form = owner.getByRole('dialog', { name: 'Publish api' })
    await form.getByLabel('Port').fill('3000')
    await owner.keyboard.press('Enter')
    await expect(form).toContainText('Creating the address. This usually takes less than a minute')
    await check('publish')
    expect(await sticksOut(owner)).toEqual([])
  })
}
