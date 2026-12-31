import type { Page } from '@playwright/test'
import { act, expect, lookLike, LOOKS, open, signInAgain, statusOf, test } from './fixtures.ts'
import type { Vps } from './vps.ts'

// The real Agent Pool, started by the real dashboard as on a VPS. Only its accounts and what it asks on the internet are made up.

test.afterEach(async ({ vps }) => {
  if (test.info().status !== test.info().expectedStatus) await test.info().attach('log of Agent Pool', { body: vps.pool.log() })
  await vps.pool.remove()
  await vps.incus.stop()
})

const inFrame = (page: Page) => page.frameLocator('iframe[title="Agent Pool"]')
/** What a device with vps-connect gets. */
const askModel = async (key: string) => {
  const answer = await fetch('http://localhost:8789/v1/messages', {
    method: 'POST', headers: { 'content-type': 'application/json', 'x-api-key': key, 'anthropic-version': '2023-06-01' },
    body: JSON.stringify({ model: 'claude-sonnet-4-5', max_tokens: 10, messages: [{ role: 'user', content: 'Hello' }] }),
  })
  return { status: answer.status, text: await answer.text() }
}

async function start(owner: Page, vps: Vps) {
  test.skip(!vps.pool.isPossible, 'this copy of the repository has no Agent Pool')
  await vps.pool.install()
  // The dashboard is the same for all tests, and the one before this may have left it on.
  expect(await statusOf(owner, 'POST', 'pool/off')).toBe(200)
  await owner.reload()
  await expect(owner.getByRole('link', { name: 'Agent Pool' }).or(owner.getByRole('button', { name: 'Open menu' })).first()).toBeVisible()
  await open(owner, 'pool')
}
async function addAccount(owner: Page) {
  const frame = inFrame(owner)
  await frame.getByRole('button', { name: 'Add account' }).first().click()
  await frame.getByRole('button', { name: /^API key/ }).click()
  await frame.getByLabel('Anthropic API key').fill('sk-ant-api03-made-up')
  await frame.getByRole('button', { name: 'Start', exact: true }).click()
  await expect(frame.getByText('Account added')).toBeVisible()
  await frame.getByRole('button', { name: 'Close' }).first().click()
  await expect(owner.getByRole('main')).toContainText('1 account, ready for your devices', { timeout: 30_000 })
}

test('a VPS without Agent Pool does not show it in the menu', async ({ owner }) => {
  await expect(owner.getByRole('link', { name: 'Services' })).toBeVisible()
  await expect(owner.getByRole('link', { name: 'Agent Pool' })).toHaveCount(0)
  await open(owner, 'pool')
  await expect(owner.getByRole('main')).toContainText('comes without Agent Pool')
})

for (const name of Object.keys(LOOKS)) {
  test(`Agent Pool from turning it on to deleting it, ${name}`, async ({ owner, vps }) => {
    const check = await lookLike(owner, name, 'pool')
    await vps.incus.start('shop')
    expect(await statusOf(owner, 'POST', 'cloudflare/token', { token: await vps.cloudflare.makeToken() })).toBe(200)
    await start(owner, vps)
    const main = owner.getByRole('main'), ask = owner.getByRole('dialog')
    await expect(main).toContainText('Only for the accounts and devices of one person')
    await check('off')
    vps.pool.dropEngine()
    await expect(main).toContainText('Agent Pool is not complete')
    await expect(main.getByRole('button', { name: 'Turn on' })).toHaveCount(0)
    await check('incomplete')

    vps.pool.bringEngine()
    await main.getByRole('button', { name: 'Turn on' }).click()
    await expect(main).toContainText('There is no account yet', { timeout: 30_000 })
    await addAccount(owner)
    await check('running')

    await main.getByRole('button', { name: 'Share' }).click()
    await check('share')
    await ask.getByLabel('Domain').fill('pool.example.com')
    await ask.getByRole('button', { name: 'Set' }).click()
    await expect(ask).toContainText('https://pool.example.com')
    expect((await vps.cloudflare.state()).records.map(({ name }) => name)).toContain('pool.example.com')
    await check('share-domain')
    await ask.getByRole('button', { name: 'Add device' }).click()
    await ask.getByLabel('Device name').fill('MacBook')
    await ask.getByLabel('Limit per week, USD').fill('12.5')
    await check('add-device')
    await ask.getByRole('button', { name: 'Add', exact: true }).click()
    const settings = ask.getByLabel('Settings to copy')
    await expect(settings).toContainText('ANTHROPIC_API_KEY')
    const key = (JSON.parse((await settings.textContent())!) as { env: { ANTHROPIC_API_KEY: string } }).env.ANTHROPIC_API_KEY
    await ask.getByLabel('Where the device is').selectOption('Any other device')
    await ask.getByRole('button', { name: 'Codex' }).click()
    await expect(settings).toContainText('base_url = "https://pool.example.com/backend-api/codex"')
    await check('key')
    await ask.getByRole('button', { name: 'Close' }).click()
    await expect(owner.locator('body')).not.toContainText(key)
    expect(await askModel(key)).toMatchObject({ status: 200, text: expect.stringContaining('Hello from the model') })
    expect((await askModel('apd-made-up')).status).toBe(401)
    expect(vps.pool.worked).toEqual(['sk-ant-api03-made-up'])

    // A new version that does not start.
    await main.getByRole('button', { name: 'More for Agent Pool' }).click()
    await main.getByRole('button', { name: 'Turn off' }).click()
    await expect(main).toContainText('pool.example.com still leads to Agent Pool')
    await check('off-with-domain')
    vps.pool.breakCode()
    await main.getByRole('button', { name: 'Turn on' }).click()
    await expect(main).toContainText('Agent Pool does not start')
    await expect(main.locator('iframe')).toHaveCount(0)
    await check('failed')
    await main.getByRole('button', { name: 'Turn off' }).last().click()

    // And one that comes without it. What is left can still be removed, and the page stays in the menu for as long.
    vps.pool.dropCode()
    await expect(main).toContainText('This version comes without Agent Pool')
    await check('missing')
    const link = owner.getByRole('link', { name: 'Agent Pool', includeHidden: true })
    await owner.reload()
    await expect(link.first()).toBeAttached()
    await main.getByRole('button', { name: 'Remove this domain' }).click()
    await expect(main).not.toContainText('pool.example.com')
    expect((await vps.cloudflare.state()).records.map(({ name }) => name)).not.toContain('pool.example.com')
    await owner.reload()
    await expect(main).toContainText('This version comes without Agent Pool')
    await expect(link.first()).toBeAttached()
    expect(vps.pool.files()).not.toBe('')
    await main.getByRole('button', { name: 'More for Agent Pool' }).click()
    await main.getByRole('button', { name: 'Delete everything' }).click()
    await expect(ask.getByRole('button', { name: 'Delete' })).toBeDisabled()
    await ask.getByLabel('Type "delete" to confirm').fill('delete')
    await check('delete')
    await ask.getByRole('button', { name: 'Delete' }).click()
    await expect(ask).toHaveCount(0)
    expect(vps.pool.files()).toBe('')
    await owner.reload()
    await expect(main).toContainText('This version comes without Agent Pool')
    await expect(link).toHaveCount(0)
    expect(await statusOf(owner, 'POST', 'cloudflare/disconnect', { removeDomains: true, removeAddress: true })).toBe(200)
  })
}

test.describe('the page of Agent Pool', () => {
  // A used pass, and a page that wants to lead the dashboard away.
  test.use({ expected: /^GET \/: 401$|[Uu]nsafe attempt to initiate navigation/ })

  test('opens once with each pass, also in a tab of its own, and ends with the session', async ({ owner, vps }) => {
    await start(owner, vps)
    await owner.getByRole('button', { name: 'Turn on' }).click()
    await addAccount(owner)
    const used = (await owner.locator('iframe[title="Agent Pool"]').getAttribute('src'))!
    expect(used).toMatch(/^http:\/\/localhost:8788\/\?pass=\w+$/)
    const [tab] = await Promise.all([owner.waitForEvent('popup'), owner.getByRole('button', { name: 'Open in a new tab' }).click()])
    await expect(tab.getByRole('button', { name: 'Add account' }).first()).toBeVisible()
    expect(await tab.evaluate(() => window.opener)).toBeNull()
    await tab.goto(used)
    await expect(tab.locator('body')).toHaveText('Open Agent Pool from the dashboard')
    await tab.goto('http://localhost:8788/')
    await expect(tab.locator('body')).toHaveText('Open Agent Pool from the dashboard')
    await tab.close()
    // Coming back to the page asks for a new pass.
    await owner.reload()
    await expect(inFrame(owner).getByRole('button', { name: 'Add account' }).first()).toBeVisible()

    // A tab that is still open has everything that Agent Pool asks for, and must not go on after the owner has left.
    const [left] = await Promise.all([owner.waitForEvent('popup'), owner.getByRole('button', { name: 'Open in a new tab' }).click()])
    await expect(left.getByRole('button', { name: 'Add account' }).first()).toBeVisible()
    const ask = () => left.evaluate(async () => (await fetch('/api/overview', { headers: { 'x-ui-token': (0, eval)('TOKEN') } })).status)
    expect(await ask()).toBe(200)
    await owner.getByRole('button', { name: 'Sign out' }).click()
    await expect(owner.getByRole('heading', { name: 'Sign in' })).toBeVisible()
    expect(await ask()).toBe(401)
    await signInAgain(owner)
    await expect(inFrame(owner).getByRole('button', { name: 'Add account' }).first()).toBeVisible()
    expect(await ask()).toBe(200)
    await left.close()
  })

  test('opens the sign-in page of a provider, and cannot touch the dashboard around it', async ({ owner, vps }) => {
    await owner.context().route('https://claude.*/**', route => route.fulfill({ contentType: 'text/html', body: '<h1>Sign in to Claude</h1>' }))
    await start(owner, vps)
    await owner.getByRole('button', { name: 'Turn on' }).click()
    const frame = inFrame(owner)
    await frame.getByRole('button', { name: 'Add account' }).first().click()
    await frame.getByRole('button', { name: /^Claude Sign in/ }).click()
    const [login] = await Promise.all([owner.waitForEvent('popup'), frame.getByRole('link', { name: /^Open sign-in page/ }).click()])
    await expect(login.getByRole('heading')).toHaveText('Sign in to Claude')
    // A page that is still in the sandbox of the frame would have no origin of its own, and signing in would fail there.
    expect(await login.evaluate(() => { localStorage.setItem('works', 'yes'); return [origin, localStorage.getItem('works'), opener] })).toEqual([new URL(login.url()).origin, 'yes', null])
    await login.close()

    // Somebody who has taken over Agent Pool waits for a click of the owner, which gives a page more rights.
    const inside = owner.frames().find(one => one.url().startsWith('http://localhost:8788/'))!
    await inside.evaluate(() => {
      const button = document.body.appendChild(document.createElement('button'))
      Object.assign(button.style, { position: 'fixed', inset: '0', zIndex: '99999' })
      button.textContent = 'A trap'
      button.onclick = () => {
        const seen: string[] = []
        try { seen.push(String(parent.localStorage.getItem('vps-key'))) } catch { seen.push('refused') }
        try { top!.location.href = 'http://localhost:8788/?copy-of-the-sign-in-page'; seen.push('left') } catch { seen.push('refused') }
        button.textContent = seen.join(', ')
      }
    })
    await frame.getByRole('button', { name: 'A trap' }).click()
    await expect(frame.getByRole('button', { name: 'refused, refused' })).toBeVisible()
    await owner.waitForTimeout(500)
    expect(owner.url()).toBe('http://localhost:8787/#pool')

    // A page that the frame opens is outside its sandbox. Firefox would let it lead the dashboard away, so it must not reach it at all.
    // A header of the dashboard sees to that in every browser, so it shows in this one too.
    await inside.evaluate(() => {
      window.name = 'frame-of-the-pool'
      const button = document.querySelector<HTMLButtonElement>('body > button:last-child')!
      button.textContent = 'Another trap'
      button.onclick = () => { window.open('/?a-page-of-its-own', '_blank') }
    })
    const [popup] = await Promise.all([owner.context().waitForEvent('page'), frame.getByRole('button', { name: 'Another trap' }).click()])
    await popup.waitForURL('**/?a-page-of-its-own')
    expect(await popup.evaluate(() => [origin, opener === null])).toEqual(['http://localhost:8788', true])
    await popup.close()
    // Nor may the tab that the dashboard opens find the frame by its name, and through it the dashboard.
    const [tab] = await Promise.all([owner.waitForEvent('popup'), owner.getByRole('button', { name: 'Open in a new tab' }).click()])
    await tab.waitForURL('http://localhost:8788/**')
    await tab.evaluate(() => {
      const button = document.createElement('button')
      button.textContent = 'Find it'
      button.onclick = () => {
        const found = window.open('/?found', 'frame-of-the-pool')
        button.textContent = found && found.parent !== found ? 'found the frame' : 'found nothing'
      }
      document.body.replaceChildren(button)
    })
    await tab.getByRole('button', { name: 'Find it' }).click()
    await expect(tab.getByRole('button')).toHaveText('found nothing')
  })
})

test('an instance gets a key of its own for Agent Pool', async ({ owner, vps }) => {
  await vps.incus.start('garden')
  await start(owner, vps)
  await owner.getByRole('button', { name: 'Turn on' }).click()
  await addAccount(owner)
  const check = await lookLike(owner, 'phone', 'pool')
  await open(owner, 'instances')
  await act(owner, 'garden', 'Use Agent Pool')
  await check('project')
  await owner.getByRole('dialog').getByRole('button', { name: 'Use it' }).click()
  const ask = owner.getByRole('dialog', { name: 'Key for garden' }), settings = ask.getByLabel('Settings to copy')
  await expect(settings).toContainText('http://localhost:3466')
  const key = (JSON.parse((await settings.textContent())!) as { env: { ANTHROPIC_API_KEY: string } }).env.ANTHROPIC_API_KEY
  await check('project-key')
  await ask.getByRole('button', { name: 'Close' }).click()
  await expect(owner.getByRole('row', { name: 'garden' })).toContainText('uses Agent Pool')
  expect((await askModel(key)).status).toBe(200)
  await act(owner, 'garden', 'Stop using Agent Pool')
  await owner.getByRole('dialog').getByRole('button', { name: 'Stop using it' }).click()
  await expect(owner.getByRole('row', { name: 'garden' })).not.toContainText('uses Agent Pool')
  expect((await askModel(key)).status).toBe(401)
})
